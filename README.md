# tinygo_rk3506

TinyGo without an operating system on the Rockchip RK3506 (three Cortex-A7
cores), for the Luckfox Lyra Zero W. For TinyGo 0.45.0.

**Status:** goroutines, floating point, garbage collection, sleep, the MMU with
caches, and crash messages work on the board and in QEMU's Cortex-A7. There is
no `machine` support yet, no interrupts, and only one core is used.

`display` draws on an 800x480 Raspberry Pi 7" display at 60 frames per second,
with two pictures in RGB565. Tested with a Waveshare one that works like it
(its control chip has ID 0xC3). It starts the panel and the backlight itself,
but it relies on U-Boot for the clocks of the display controller and the MIPI
link. For that, the MIPI display in `luckfox-config` has to be an 800x480 one.
It also reads the first finger from the display's touch chip, and `Turn` copies
an upright 480x800 picture onto the display when that stands on its side.
`OpenTurner` does the same with the chip's 2D engine (RGA2), in 1.1 ms instead of
3.3 for the whole picture. `cmd/rgatest` checks and measures that.

`usb` is a USB host for the port that the board's hub and Wi-Fi chip (an
AIC8800DC) are on. It polls, and does control and bulk transfers with
high-speed devices. `aic8800` loads the Wi-Fi chip's firmware, starts it,
calibrates the radio and lists the networks around, in 1.2 seconds in all.
`Connect` logs in to a network with WPA2 or without a password, and `Send` and
`Receive` pass Ethernet frames. There is no WPA3, and only 802.11n on 20 MHz.
`UseAntenna` chooses between the board's own antenna and the one on its
connector.

`wifinet` puts the internet on top, with
[lneto](https://github.com/soypat/lneto): `Join` connects and gets an address by
DHCP, and from then on Go's `net` and `net/http` work, with TCP, UDP and DNS on
IPv4. There is no TLS, so no https. When the connection is lost, `Status` says
so, open TCP connections fail, and the program has to call `Join` again.

The firmware isn't in this repository, because its license terms aren't clear:
`tools/firmware.sh` downloads it. `aic8800` is based on AICSemi's Linux driver,
so it and programs that contain it are under the GPL, version 2 (see
`aic8800/LICENSE`).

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
Nothing is written to flash: power off and on, and the board starts Linux as
before.

Ctrl-C on the serial port restarts the board while a program of ours sleeps,
prints, reads input or has ended, so the next `run` needs no power cycle. Other
keys that you type into `run` go to the program.

`tools/build.sh` also builds packages of other modules. The weather app
[tinyweather](../tinyweather), made with TinyWidget, is 7.7 MB, mostly pictures,
and takes about 50 seconds to load:

    tools/build.sh rk3506 ../tinyweather
    go run ./cmd/run build/tinyweather-rk3506.elf

## Run in QEMU

    tools/build.sh a7virt ./cmd/selftest
    qemu-system-arm -M virt -cpu cortex-a7 -m 128 -nographic -kernel build/selftest-a7virt.elf

`cmd/crash` reads a bad address on purpose, to show the crash message.

`cmd/memtest` checks and measures the routines in `memory-a7.s`.

On the board only, `cmd/displaytest` shows a test pattern on the MIPI display,
`cmd/touchtest` draws where you touch, `cmd/usbtest` lists the USB devices,
`cmd/wifitest` reads the Wi-Fi chip's ID, `cmd/wifistart` starts the chip several
times, and `cmd/wifiscan` lists the networks that each antenna hears.
`cmd/wificonnect` connects to the network in `cmd/wificonnect/network.txt`, which
git ignores (lines `name=` and `password=`), and fetches pages from the
internet. The password is then also in the program in `build`. The last three need
`tools/firmware.sh` first.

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
