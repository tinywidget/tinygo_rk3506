//go:build rk3506

package flash

import (
	"encoding/binary"
	"errors"
	"runtime/volatile"
	"time"
	"unsafe"
)

// The controller is Rockchip's "FSPI", version 9. Register names are Linux's.
const (
	fspi    = uintptr(0xFF48_8000)
	ctrl    = fspi + 0x000
	imr     = fspi + 0x004 // interrupts that are off
	iclr    = fspi + 0x008
	rcvr    = fspi + 0x010 // 1: reset the state and the FIFOs
	abit    = fspi + 0x018 // address bits - 1
	fsr     = fspi + 0x020 // bits 8-12: free words to send; 16-20: received ones
	sr      = fspi + 0x024 // 1: busy
	version = fspi + 0x02C
	lenCtrl = fspi + 0x088 // 1: the length is in lenExt
	lenExt  = fspi + 0x08C
	command = fspi + 0x100
	address = fspi + 0x104
	// Reading data while there is none stops the whole chip for good.
	data = fspi + 0x108

	ctrlFallingEdge = 1 << 1 // the rest 0: one data line
	commandWrite    = 1 << 12
	commandAddr24   = 1 << 14
	commandAddrBits = 3 << 14 // as many as in abit
)

func load(r uintptr) uint32     { return volatile.LoadUint32((*uint32)(unsafe.Pointer(r))) }
func store(r uintptr, v uint32) { volatile.StoreUint32((*uint32)(unsafe.Pointer(r)), v) }

var errStuck = errors.New("flash: the controller doesn't answer")

// waitFor waits until one of the bits in mask is set, or none if not set.
func waitFor(r uintptr, mask uint32, set bool) error {
	for start := time.Now(); load(r)&mask != 0 != set; {
		if time.Since(start) > 10*time.Millisecond {
			return errStuck
		}
	}
	return nil
}

type controller struct{}

// Open starts the controller. It relies on U-Boot for the clock and the pins.
func Open() (*Chip, error) {
	if load(version)&0xFFFF != 9 {
		return nil, errStuck
	}
	if err := waitFor(sr, 1, false); err != nil {
		return nil, err
	}
	store(imr, 0xFFFFFFFF)
	store(lenCtrl, 1)
	if err := reset(); err != nil {
		return nil, err
	}
	return open(controller{})
}

func reset() error {
	store(rcvr, 1)
	err := waitFor(rcvr, 1, false)
	store(iclr, 0xFFFFFFFF)
	return err
}

func (controller) do(o op) error {
	err := transfer(o)
	if err != nil {
		reset()
	}
	return err
}

// transfer doesn't let other goroutines run.
func transfer(o op) error {
	cmd := uint32(o.code)
	switch o.addrBytes {
	case 0:
	case 3:
		cmd |= commandAddr24
	default:
		cmd |= commandAddrBits
		store(abit, uint32(o.addrBytes*8-1))
	}
	if len(o.in) == 0 && (len(o.out) > 0 || o.addrBytes > 0) {
		cmd |= commandWrite
	}
	store(lenExt, uint32(len(o.in)+len(o.out)))
	store(ctrl, ctrlFallingEdge)
	store(command, cmd)
	if o.addrBytes > 0 {
		store(address, o.addr)
	}
	var word [4]byte
	for p := o.out; len(p) > 0; {
		if err := waitFor(fsr, 0x1F<<8, true); err != nil {
			return err
		}
		word = [4]byte{}
		p = p[copy(word[:], p):]
		store(data, binary.LittleEndian.Uint32(word[:]))
	}
	for p := o.in; len(p) > 0; {
		if err := waitFor(fsr, 0x1F<<16, true); err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(word[:], load(data))
		p = p[copy(p, word[:]):]
	}
	return waitFor(sr, 1, false)
}
