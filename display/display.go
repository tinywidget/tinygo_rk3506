//go:build rk3506

// Package display draws on an 800x480 Raspberry Pi 7" display, or one that
// works like it, on the RK3506's MIPI connector. U-Boot has to have started the
// display controller (VOP) and the DSI link's clock. The panel and its timing
// are set here, see panel.go.
package display

import (
	"errors"
	"runtime/volatile"
	"time"
	"unsafe"
)

// VOP registers. The chip's manual has no chapter on it; these come from
// rk3506.h in Rockchip's HAL.
const (
	vop        = uintptr(0xFF60_0000)
	cfgDone    = vop + 0x000 // bit 0: use the new settings from the next frame
	sysCtrl2   = vop + 0x018 // bit 1: standby
	standby    = 1 << 1
	win1Ctrl0  = vop + 0x090 // bit 0 on, bits 4-6 pixel format, bit 12 swap R and B
	win1Vir    = vop + 0x098 // line length in 32-bit words
	win1Mst    = vop + 0x0A0 // picture address
	win1Info   = vop + 0x0A4 // height-1, width-1
	win1Start  = vop + 0x0A8 // where the picture starts, y and x
	win1Key    = vop + 0x0AC
	win1Alpha  = vop + 0x0BC
	hTotalSync = vop + 0x100 // line length, end of sync
	hActive    = vop + 0x104 // first and last+1 visible column
	vTotalSync = vop + 0x108 // lines in all, end of sync
	vActive    = vop + 0x10C // first and last+1 visible line
	formatRGB5 = 2           // RGB565
)

func load(r uintptr) uint32     { return volatile.LoadUint32((*uint32)(unsafe.Pointer(r))) }
func store(r uintptr, v uint32) { volatile.StoreUint32((*uint32)(unsafe.Pointer(r)), v) }

//export a7_dcache_clean
func dcacheClean(start, end uintptr)

// Display has two pictures: one on the screen, one to draw in.
type Display struct {
	W, H  int
	bufs  [2][]uint16
	back  int
	start uint32 // screen position of the first pixel
}

// Open takes over the screen. It fails if U-Boot didn't start its
// side of it.
func Open() (*Display, error) {
	known := findPanel()
	if known {
		if err := startPanel(); err != nil {
			return nil, err
		}
	}
	h, v := load(hActive), load(vActive)
	w := int(h&0xFFFF) - int(h>>16)
	ht := int(v&0xFFFF) - int(v>>16)
	if w <= 0 || ht <= 0 || w > 1280 || ht > 1280 || w%2 != 0 {
		return nil, errors.New("display: U-Boot has not started a screen")
	}
	d := &Display{W: w, H: ht, start: v>>16<<16 | h>>16}
	for i := range d.bufs {
		// Starting on a cache line keeps other data out of the picture's lines.
		b := make([]uint16, w*ht+64)
		skip := (64 - uintptr(unsafe.Pointer(&b[0]))%64) % 64 / 2
		d.bufs[i] = b[skip : int(skip)+w*ht]
	}
	// A black picture first, so that nothing else shows when it lights up.
	if err := d.Show(); err != nil {
		return nil, err
	}
	if known {
		if err := d.SetBacklight(255); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// Frame returns the picture to draw in, RGB565, line by line. After Show it is
// the other one, which holds the frame before.
func (d *Display) Frame() []uint16 { return d.bufs[d.back] }

// Show puts Frame on the screen and waits until the screen has changed over,
// so a loop around it runs at the screen's rate without tearing.
func (d *Display) Show() error {
	d.Flip()
	return d.Wait()
}

// Flip is Show without waiting. Call Wait before drawing in the next Frame:
// until then the screen still shows it.
func (d *Display) Flip() {
	b := d.bufs[d.back]
	first := uintptr(unsafe.Pointer(&b[0]))
	dcacheClean(first, first+uintptr(len(b))*2)
	store(win1Ctrl0, load(win1Ctrl0)&^(7<<4|1<<12)|formatRGB5<<4|1)
	store(win1Vir, uint32(d.W/2))
	store(win1Info, uint32(d.H-1)<<16|uint32(d.W-1))
	store(win1Start, d.start)
	store(win1Key, 0)
	store(win1Alpha, 0)
	store(win1Mst, uint32(first))
	store(cfgDone, load(cfgDone)|1)
	d.back ^= 1
}

// Wait returns when the picture of the last Flip is on the screen. Meanwhile
// other goroutines run, and Ctrl-C on the serial port works.
func (d *Display) Wait() error {
	for t := time.Now(); load(cfgDone)&1 != 0; time.Sleep(20 * time.Microsecond) {
		d.pollTouch()
		if time.Since(t) > 100*time.Millisecond {
			return errors.New("display: the screen isn't running")
		}
	}
	return nil
}
