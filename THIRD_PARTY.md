# Work by others

tinygo_rk3506 itself is under the Apache License 2.0, see [LICENSE](LICENSE).

These files started as TinyGo 0.45.0's and were changed for this chip. TinyGo is
under the BSD 3-clause license, see [licenses/tinygo.txt](licenses/tinygo.txt):

- `tinygo/src/internal/task/task_stack_cortexa.go` and `.S`
- the runtime, interrupt and machine files in `tinygo/src`, where they follow
  TinyGo's files for other chips

`camera/jpeg` is a copy of the decoder in Go 1.27's `image/jpeg`, changed to use its
memory again. Go is under the BSD 3-clause license, see [licenses/go.txt](licenses/go.txt).

`tools/mkroot.sh` combines them with the TinyGo that you have installed, so
programs also contain what TinyGo itself puts in.

## What the drivers were worked out from

Rockchip's manual leaves out several parts of the chip. Register names, addresses,
values and the order of steps come from reading these:

| Where | Source | Its license |
| --- | --- | --- |
| `display` | `rk3506.h` in Rockchip's HAL | BSD 3-clause |
| `display/panel.go` | Linux's `tc358762` and `dw-mipi-dsi` drivers | GPL 2.0 |
| `display/rga.go`, `rgacmd.go` | Linux's `rockchip-rga` driver | GPL 2.0 |
| `flash/fspi.go` | Linux's `spi-rockchip-sfc.c` | GPL 2.0 |
| `usb/dwc2_rk3506.go` | Linux's `dwc2` driver, for transfers through a hub | GPL 2.0 or BSD 3-clause |
| `usb/dwc2_rk3506.go` | clock and PHY settings in Rockchip's Linux | GPL 2.0 |

The code was written for this project in Go.
