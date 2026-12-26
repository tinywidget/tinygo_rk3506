//go:build rk3506

package display

import (
	"errors"
	"time"
)

// The panel: a Raspberry Pi 7" display or a Waveshare one that acts like it.
// It has a control chip on I2C for power and backlight, and a TC358762 that
// turns MIPI DSI into the panel's parallel signals. The board's U-Boot starts
// newer Waveshare displays, which use other registers, so this does it. The
// steps and values follow Linux's tc358762 and dw-mipi-dsi drivers.
const (
	panelAddr = 0x45

	panelID     = 0x80 // 0xDE or 0xC3
	panelScan   = 0x81 // bit 2: mirror left-right, bit 3: up-down
	panelStatus = 0x82 // bit 0: power is on
	panelPower  = 0x85
	panelLight  = 0x86 // 0-255
)

// MIPI DSI controller registers, from rk3506.h in Rockchip's HAL.
const (
	dsi         = uintptr(0xFF64_0000)
	dsiPower    = dsi + 0x04 // 0: reset, 1: run
	dsiMode     = dsi + 0x34 // 0: send the picture, 1: send commands
	dsiVideo    = dsi + 0x38
	dsiHSync    = dsi + 0x48 // these three count bytes on the data lane
	dsiHBack    = dsi + 0x4C
	dsiHTotal   = dsi + 0x50
	dsiVSync    = dsi + 0x54
	dsiVBack    = dsi + 0x58
	dsiCmdMode  = dsi + 0x68
	dsiHeader   = dsi + 0x6C
	dsiPayload  = dsi + 0x70
	dsiStatus   = dsi + 0x74 // bit 0: no commands waiting, bit 2: no data waiting
	dsiErrors   = dsi + 0xC0 // cleared by reading
	pixelsLost  = 1 << 7     // in dsiErrors: the pixel buffer was full
	dclkDivider = uintptr(0xFF9A_03F0)
)

// Panel timing in pixels and lines. The TC358762 makes its pixel clock by
// dividing the DSI byte clock by 3, and U-Boot sets that to 100 MHz. So the
// pixel clock has to be 33.33 MHz, a third of it, or the colours come out
// wrong. The long front porch brings that down to 60 frames per second.
const (
	panelW, panelH = 800, 480

	hSync, hBack, hTotal = 2, 46, 1087
	vSync, vBack, vTotal = 2, 22, 511
	hFront               = hTotal - hSync - hBack - panelW
	vFront               = vTotal - vSync - vBack - panelH
)

// bridgeSetup is what Linux's tc358762 driver sends: registers and values.
var bridgeSetup = [...][2]uint32{
	{0x0420, 0},      // no output yet
	{0x0464, 0x040F}, // pixel clock: byte clock / 3
	{0x0210, 3},      // use the clock lane and data lane 0
	{0x0164, 5},      // lane timing
	{0x0168, 5},
	{0x0144, 0},
	{0x0148, 0},
	{0x0114, 3},
	{0x0424, hBack<<16 | hSync},
	{0x0428, hFront<<16 | panelW},
	{0x042C, vBack<<16 | vSync},
	{0x0430, vFront<<16 | panelH},
	{0x0434, 1},                          // use the timing above
	{0x0420, 1<<20 | 1<<8 | 5<<4 | 1<<1}, // clock polarity, output on, RGB888, own timing
}

// findPanel says whether the panel is of this kind.
func findPanel() bool {
	id, err := i2cRead(panelAddr, panelID)
	return err == nil && (id == 0xDE || id == 0xC3)
}

// startPanel switches the panel off and on and sets it up, with the backlight
// still off. The picture has to stand still meanwhile: pixels that arrive
// while the DSI controller sends commands stay in its buffer, and then every
// line comes out too far to the right.
func startPanel() error {
	store(sysCtrl2, load(sysCtrl2)|standby)
	store(cfgDone, load(cfgDone)|1)
	time.Sleep(40 * time.Millisecond) // the frame that is on its way

	for _, w := range [][2]byte{{panelLight, 0}, {panelPower, 0}} {
		if err := i2cWrite(panelAddr, w[0], w[1]); err != nil {
			return err
		}
	}
	time.Sleep(100 * time.Millisecond)
	if err := i2cWrite(panelAddr, panelPower, 1); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	if s, err := i2cRead(panelAddr, panelStatus); err != nil || s&1 == 0 {
		return errors.New("display: the panel didn't switch on")
	}
	if err := i2cWrite(panelAddr, panelScan, 1<<2); err != nil {
		return err
	}

	store(dclkDivider, 0xFF<<16|(45-1)) // 1500 MHz / 45; the upper half selects the bits
	store(hTotalSync, hTotal<<16|hSync)
	store(hActive, (hSync+hBack)<<16|(hSync+hBack+panelW))
	store(vTotalSync, vTotal<<16|vSync)
	store(vActive, (vSync+vBack)<<16|(vSync+vBack+panelH))

	setMode(1)
	store(dsiCmdMode, 0x0F_7F00) // send commands at low speed
	store(dsiVideo, 0xBF00)      // with sync pulses, low speed between lines
	store(dsiHSync, hSync*3)
	store(dsiHBack, hBack*3)
	store(dsiHTotal, hTotal*3)
	store(dsiVSync, vSync)
	store(dsiVBack, vBack)
	for _, w := range bridgeSetup {
		if err := bridgeWrite(w[0], w[1]); err != nil {
			return err
		}
	}
	time.Sleep(100 * time.Millisecond)
	for _, reg := range [...]uint32{0x0104, 0x0204} { // start receiving
		if err := bridgeWrite(reg, 1); err != nil {
			return err
		}
	}
	time.Sleep(100 * time.Millisecond)
	setMode(0)

	load(dsiErrors) // forget old ones
	store(sysCtrl2, load(sysCtrl2)&^standby)
	store(cfgDone, load(cfgDone)|1)
	time.Sleep(40 * time.Millisecond)
	if load(dsiErrors)&pixelsLost != 0 {
		return errors.New("display: the DSI controller lost pixels")
	}
	return nil
}

// setMode resets the DSI controller around the switch, as Linux does.
func setMode(m uint32) {
	store(dsiPower, 0)
	store(dsiMode, m)
	time.Sleep(time.Millisecond)
	store(dsiPower, 1)
}

// bridgeWrite sends a DSI generic long write: a 16-bit register and a 32-bit
// value, low byte first.
func bridgeWrite(reg, value uint32) error {
	store(dsiPayload, reg|value<<16)
	store(dsiPayload, value>>16)
	store(dsiHeader, 0x29|6<<8)
	for t := time.Now(); load(dsiStatus)&5 != 5; {
		if time.Since(t) > 20*time.Millisecond {
			return errors.New("display: the DSI command wasn't sent")
		}
	}
	return nil
}

// SetBacklight sets the brightness, 0 to 255.
func (d *Display) SetBacklight(level uint8) error {
	return i2cWrite(panelAddr, panelLight, level)
}
