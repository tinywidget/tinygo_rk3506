//go:build rk3506

package display

import (
	"errors"
	"runtime"
	"time"
	"unsafe"
)

// RGA2, the chip's 2D engine, turns pictures without the CPU. The chip's manual
// has no chapter on it. Registers and clocks come from rk3506.h in Rockchip's
// HAL, the way to start it from Linux's rockchip-rga driver.
const (
	rga        = uintptr(0xFF61_0000)
	rgaSys     = rga + 0x00
	rgaCmdCtrl = rga + 0x04 // bit 0: run the command
	rgaCmdBase = rga + 0x08
	rgaInt     = rga + 0x10
	rgaVersion = rga + 0x28

	rgaCommands = 1<<1 | 1<<5 // in rgaSys: take commands from RAM, reset itself after each

	rgaErrors = 1<<0 | 1<<1 | 1<<17         // in rgaInt: bus, internal, scaling
	rgaDone   = 1 << 2                      // the command has ended
	rgaClear  = 1<<4 | 1<<5 | 1<<6 | 1<<19  // forget these four
	rgaReport = 1<<8 | 1<<9 | 1<<10 | 1<<18 // tell about them

	// Clock and reset unit. The upper half of a value selects the bits.
	cruGate21  = uintptr(0xFF9A_0854) // 0: clock on
	cruReset21 = uintptr(0xFF9A_0A54) // 1: in reset
	cruRGABits = 1<<6 | 1<<7 | 1<<8   // bus, memory and core
)

//export a7_dcache_discard
func dcacheDiscard(start, end uintptr)

// Turner turns pictures with RGA2. There is only one, so use one Turner.
type Turner struct {
	mem        []uint32
	cmd        *[32]uint32 // on cache lines of its own
	busy       bool
	begun      time.Time
	first, end uintptr // what the running job writes in
}

// OpenTurner switches the engine on.
func OpenTurner() (*Turner, error) {
	store(cruGate21, cruRGABits<<16)
	store(cruReset21, cruRGABits<<16|cruRGABits)
	time.Sleep(10 * time.Microsecond)
	store(cruReset21, cruRGABits<<16)
	time.Sleep(10 * time.Microsecond)
	if v := load(rgaVersion); v == 0 || v == 0xFFFF_FFFF {
		return nil, errors.New("display: the 2D engine doesn't answer")
	}
	t := &Turner{mem: make([]uint32, 32+32)}
	skip := (64 - uintptr(unsafe.Pointer(&t.mem[0]))%64) % 64 / 4
	t.cmd = (*[32]uint32)(unsafe.Pointer(&t.mem[skip]))
	return t, nil
}

// Version returns the engine's version register.
func (t *Turner) Version() uint32 { return load(rgaVersion) }

// Start begins the same job as the function Turn, and returns while the engine
// works. Until Wait has returned, don't touch to and don't write in from.
//
// to has to start on a cache line (64 bytes), and its lines have to be whole
// cache lines: h is a multiple of 32. The pictures of a Display are like that.
func (t *Turner) Start(to, from []uint16, w, h, x0, y0, x1, y1 int, leftUp bool) error {
	if t.busy {
		return errors.New("display: the 2D engine is still busy")
	}
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 || w%8 != 0 || h%32 != 0 || len(to) < w*h || len(from) < w*h {
		return errors.New("display: sizes that the 2D engine can't turn")
	}
	dst, src := uintptr(unsafe.Pointer(&to[0])), uintptr(unsafe.Pointer(&from[0]))
	if dst%64 != 0 {
		return errors.New("display: the target doesn't start on a cache line")
	}
	x0, y0 = max(x0, 0)&^7, max(y0, 0)&^7
	x1, y1 = min((x1+7)&^7, w), min((y1+7)&^7, h)
	if x0 >= x1 || y0 >= y1 {
		return nil
	}
	first, end := rgaTurn(t.cmd, uint32(dst), uint32(src), w, h, x0, y0, x1, y1, leftUp)
	t.first, t.end = dst+uintptr(first*h)*2, dst+uintptr(end*h)*2

	// The engine reads and writes RAM, not the cache. What the CPU wrote has
	// to get there first. The target must not stay in the cache either: a
	// changed line would later be written over the engine's pixels.
	dcacheClean(src+uintptr(y0*w)*2, src+uintptr(y1*w)*2)
	dcacheClean(t.first, t.end)
	dcacheDiscard(t.first, t.end)
	cmd := uintptr(unsafe.Pointer(t.cmd))
	dcacheClean(cmd, cmd+128)

	store(rgaSys, 0)
	store(rgaSys, rgaCommands)
	store(rgaInt, rgaClear|rgaReport)
	store(rgaCmdBase, uint32(cmd))
	t.busy, t.begun = true, time.Now()
	store(rgaCmdCtrl, 1)
	return nil
}

// Wait returns when the job is done. Meanwhile other goroutines run.
func (t *Turner) Wait() error {
	if !t.busy {
		return nil
	}
	var err error
	for {
		got := load(rgaInt)
		if got&rgaErrors != 0 {
			err = errors.New("display: the 2D engine reports an error")
			break
		}
		if got&rgaDone != 0 {
			break
		}
		if time.Since(t.begun) > 100*time.Millisecond {
			err = errors.New("display: the 2D engine doesn't finish")
			break
		}
		runtime.Gosched()
	}
	if err != nil { // stop it, so that it doesn't write later on
		store(cruReset21, cruRGABits<<16|cruRGABits)
		time.Sleep(10 * time.Microsecond)
		store(cruReset21, cruRGABits<<16)
	} else {
		store(rgaInt, rgaClear)
	}
	// The CPU may have read ahead into the target while it was changing.
	dcacheDiscard(t.first, t.end)
	t.busy = false
	return err
}
