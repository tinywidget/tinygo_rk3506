# tinygo_rk3506

TinyGo without an operating system on the Rockchip RK3506 (three Cortex-A7
cores), for the Luckfox Lyra Zero W. For TinyGo 0.45.0.

**Status:** goroutines, floating point, garbage collection, sleep, the MMU with
caches, and crash messages work on the board and in QEMU's Cortex-A7. There is
no `machine` support yet, and only one core is used. `irq` calls functions for the
chip's interrupts; on the board only.

`display` draws on an 800x480 Raspberry Pi 7" display at 60 frames per second,
with two pictures in RGB565. Tested with a Waveshare one that works like it
(its control chip has ID 0xC3). It starts the panel and the backlight itself,
but it relies on U-Boot for the clocks of the display controller and the MIPI
link. For that, the MIPI display in `luckfox-config` has to be an 800x480 one.
It also reads the first finger from the display's touch chip, and `Turn` copies
an upright 480x800 picture onto the display when that stands on its side.
`OpenTurner` does the same with the chip's 2D engine (RGA2), in 1.1 ms instead of
3.3 for the whole picture. `cmd/rgatest` checks and measures that.

`usb` is a USB 2.0 host for the port that the board's hub and Wi-Fi chip (an
AIC8800DC) are on. It does all four kinds of transfer, several at a time, also with
full-speed and low-speed devices behind a hub, and notices what is plugged in and out
(`Host.Watch`). So Wi-Fi, a camera, a mouse and a game controller work together.
Isochronous transfers are for receiving only. The driver for the Wi-Fi chip has its own
repository, [tiny_aic8800](https://github.com/tinywidget/tiny_aic8800). With it, Go's
`net` works over Wi-Fi. The one for keyboards, mice and controllers is in
[TinyWidget](https://github.com/tinywidget/tinywidget).

`camera` receives pictures from a USB webcam that sends JPEG ("UVC, MJPEG"), and
`camera/jpeg` decodes them without using new memory for each. The camera sends each piece
only once, so an interrupt handler collects them, 8000 times a second. A program has to
call `Poll` or `Next` at least every 60 ms. Tried with an EMEET SmartCam C960:
`cmd/camtest` counts its pictures.

`flash` reads, erases and writes the board's own flash, a Winbond W25N02KV. It
relies on U-Boot for the controller's clock and pins. The weather app keeps its
settings there. `cmd/flashtest` tests it on two empty blocks.

## How it works

TinyGo has no Cortex-A target, so `tools/mkroot.sh` makes a copy of the
installed TinyGo in `build/tinygoroot` (links, not files) and adds the files
in `tinygo/`. The installed TinyGo isn't changed.

- `tinygo/targets/cortex-a7.s`: startup and exception vectors
- `tinygo/src/runtime/runtime_cortexa.go`: the runtime; `runtime_rk3506.go`
  and `runtime_a7virt.go` hold what differs between the board and QEMU
- `tinygo/src/internal/task/task_stack_cortexa.*`: the goroutine switch.
  TinyGo's own one for ARM doesn't save d8-d15, so goroutines damage each
  other's floating-point values, and the stacks have to be aligned to 8 bytes
- `tinygo/targets/memory-a7.s`: memcpy, memmove, memset and turning a picture,
  with NEON. TinyGo's own ones for this target go byte by byte
- `cmd/run`: loads a program into the board's RAM over serial

## Run on the board

Connect a 3.3 V serial adapter that can do 1500000 baud to UART0. We use a
XIAO RP2350 with Raspberry Pi's `debugprobe_on_pico2.uf2` (v2.3.1):
D9 to the Lyra's RX, D3 to its TX, GND to GND.

    tools/build.sh rk3506 ./cmd/selftest
    go run ./cmd/run build/selftest-rk3506.elf

Then power the board off and on, without holding BOOT. `run` stops the boot
at the prompt of the board's own U-Boot, types in a small receiver
(`tools/loader`) with U-Boot's `mw` command, and sends the program to it.
`run` writes nothing to flash: power off and on, and the board starts what is on
it as before.

Ctrl-C on the serial port restarts the board while a program of ours sleeps,
prints, reads input or has ended, so the next `run` needs no power cycle. Other
keys that you type into `run` go to the program.

`tools/build.sh` also builds packages of other modules. The weather app
[tinyweather](https://github.com/tinywidget/tinyweather), made with
[TinyWidget](https://github.com/tinywidget/tinywidget), is 7.7 MB, mostly pictures,
and takes about 50 seconds to load. With it, TinyWidget and tiny_aic8800 next to
this folder:

    tools/build.sh rk3506 ../tinyweather
    go run ./cmd/run build/tinyweather-rk3506.elf

## How fast it is

Measured on the board, on one core. A picture is 480x800 pixels in RGB565, 768,000
bytes.

| | Time |
|---|---|
| Copy a picture in memory (`cmd/memtest`) | 0.8 ms |
| Clear one | 0.3 ms |
| Turn one onto the display with the CPU (`cmd/rgatest`) | 3.3 ms |
| Turn one with the 2D engine | 1.1 ms, the CPU is busy for 0.25 ms of it |
| Decode a JPEG of 640x480 with Go's `image/jpeg` | 25.6 ms |
| Decode one of 1280x720 | 71.9 ms |
| Receive from a webcam, up to 1920x1080 | about 28 pictures a second (`cmd/camtest`) |
| Download over Wi-Fi, with tiny_aic8800 | about 500 KB/s |

The weather app scrolls at the display's 60 frames per second, with 2.2 ms of work
per frame. Its README has
[the details](https://github.com/tinywidget/tinyweather#how-fast-it-is).

## Run in QEMU

    tools/build.sh a7virt ./cmd/selftest
    qemu-system-arm -M virt -cpu cortex-a7 -m 128 -nographic -kernel build/selftest-a7virt.elf

`cmd/crash` reads a bad address on purpose, to show the crash message.

`cmd/memtest` checks and measures the routines in `memory-a7.s`.

On the board only, `cmd/displaytest` shows a test pattern on the MIPI display,
`cmd/touchtest` draws where you touch, and `cmd/usbtest` lists the USB devices.

The target's name for the compiler ends in `linux-gnueabihf`, though there is
no Linux. With another name, TinyGo builds the C library to take floats in
other registers than Go passes them in, and then `math.Exp`, `math.Floor` and
others return wrong results. `cmd/selftest` checks that.

## Memory

RAM is mapped cached and the devices from 0xFF000000 uncached. Anything else,
including the first MB, faults, so a nil pointer gives a crash message. The
MMU has to be on: with it off, the atomic instructions that Go needs fault.

| Address | Use |
|---|---|
| 0x00001000 | OP-TEE, Rockchip's secure firmware (don't touch) |
| 0x02080000 | our program, then its heap, up to 0x06080000 |
| 0x03000000 | the receiver, only while loading |
| 0x1C4FB170 and up | U-Boot; its framebuffer for the display is at 0x1D900000 |

## Sources

- RK3506 TRM Part 1: https://github.com/DeciHD/rockchip_docs
- Rockchip HAL (BSD-3): https://github.com/ArmSoM/rk3506-rkr4.2-sdk

## License

Copyright 2026 John Harris. Licensed under the Apache License, Version 2.0, see
[LICENSE](LICENSE). [THIRD_PARTY.md](THIRD_PARTY.md) lists what comes from others.
