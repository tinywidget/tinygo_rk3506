//go:build rk3506

package usb

import (
	"errors"
	"runtime/volatile"
	"time"
	"unsafe"
)

// The controller is a Synopsys DWC2 ("OTG1" in the TRM). Register names are
// Synopsys's. The clock and PHY settings are the ones that Rockchip's Linux
// uses.
const (
	cru     = uintptr(0xFF9A_0000)
	gate1   = cru + 0x804
	gate7   = cru + 0x81C
	grfPhy1 = uintptr(0xFF28_8000) + 0x70 // bits 0-8: suspend the PHY's port 1
	phy     = uintptr(0xFF2B_0000)

	dwc2      = uintptr(0xFF78_0000)
	gahbcfg   = dwc2 + 0x008
	gusbcfg   = dwc2 + 0x00C
	grstctl   = dwc2 + 0x010
	gintsts   = dwc2 + 0x014
	gintmsk   = dwc2 + 0x018
	grxfsiz   = dwc2 + 0x024
	gnptxfsiz = dwc2 + 0x028
	gsnpsid   = dwc2 + 0x040
	ghwcfg2   = dwc2 + 0x048
	ghwcfg3   = dwc2 + 0x04C
	ghwcfg4   = dwc2 + 0x050
	hptxfsiz  = dwc2 + 0x100
	hcfg      = dwc2 + 0x400
	hprt0     = dwc2 + 0x440
	pcgctl    = dwc2 + 0xE00

	// Channel 0, the only one used.
	hcchar = dwc2 + 0x500
	hcsplt = dwc2 + 0x504
	hcint  = dwc2 + 0x508
	hctsiz = dwc2 + 0x510
	hcdma  = dwc2 + 0x514

	prtConnected = 1 << 0
	prtEnabled   = 1 << 2
	prtReset     = 1 << 8
	prtPower     = 1 << 12
	// Writing 1 to these clears them, and for prtEnabled turns the port off.
	prtWriteClears = 1<<1 | prtEnabled | 1<<3 | 1<<5

	chEnable  = 1 << 31
	chDisable = 1 << 30

	intDone   = 1 << 0
	intHalted = 1 << 1
	intStall  = 1 << 3
)

func load(r uintptr) uint32     { return volatile.LoadUint32((*uint32)(unsafe.Pointer(r))) }
func store(r uintptr, v uint32) { volatile.StoreUint32((*uint32)(unsafe.Pointer(r)), v) }

// change sets the bits in mask to those in v.
func change(r uintptr, mask, v uint32) { store(r, load(r)&^mask|v) }

//export a7_dcache_clean
func dcacheClean(start, end uintptr)

//export a7_dcache_discard
func dcacheDiscard(start, end uintptr)

// waitFor returns whether the bits in mask became want in time.
func waitFor(r uintptr, mask, want uint32, d time.Duration) bool {
	for start := time.Now(); load(r)&mask != want; time.Sleep(10 * time.Microsecond) {
		if time.Since(start) > d {
			return load(r)&mask == want
		}
	}
	return true
}

const (
	bufSize   = 16384 // a multiple of every packet size and of a cache line
	cacheLine = 64
)

type controller struct {
	buf []byte // the controller reads and writes only this
}

// Open starts the controller. Nothing from U-Boot is needed.
func Open() (*Host, error) {
	// Clocks: the upper half of the register says which bits to change, and
	// 0 is on. They have to run before the controller can be read.
	store(gate1, 1<<4<<16)
	store(gate7, 0xF<<8<<16)
	time.Sleep(10 * time.Microsecond)

	// Port 1 of the PHY. It gives the controller its clock.
	store(grfPhy1, 0x1FF<<16)
	change(phy+0x41C, 0x3F<<2, 0x27<<2) // 480 MHz output
	change(phy+0x430, 1<<2|7<<4, 5<<4)  // receiver off in suspend; signal level
	change(phy+0x494, 0xF<<3, 3<<3)
	time.Sleep(2 * time.Millisecond)

	if id := load(gsnpsid); id>>16 != 0x4F54 {
		return nil, errors.New("usb: the controller doesn't answer")
	}
	if load(ghwcfg2)>>3&3 != 2 {
		return nil, errors.New("usb: the controller has no DMA")
	}
	store(gahbcfg, 0) // no interrupts
	store(gintmsk, 0)
	if err := resetCore(); err != nil {
		return nil, err
	}
	// The built-in PHY, always as a host.
	width := uint32(1 << 3) // 16 bits
	if load(ghwcfg4)>>14&3 == 0 {
		width = 0
	}
	change(gusbcfg, 1<<30|1<<9|1<<8|1<<6|1<<4|1<<3, 1<<29|width)
	if err := resetCore(); err != nil { // makes it use the PHY settings
		return nil, err
	}
	if !waitFor(gintsts, 1, 1, 200*time.Millisecond) {
		return nil, errors.New("usb: the controller doesn't become a host")
	}
	store(pcgctl, 0)
	change(hcfg, 1<<23|7, 0)
	store(gahbcfg, 1<<5|7<<1) // DMA, in bursts of 16

	// Its memory, in words: receiving, sending, and sending on a schedule.
	const rx, tx, periodic = 525, 128, 256
	if load(ghwcfg3)>>16 < rx+tx+periodic {
		return nil, errors.New("usb: the controller has too little memory")
	}
	store(grxfsiz, rx)
	store(gnptxfsiz, tx<<16|rx)
	store(hptxfsiz, periodic<<16|(rx+tx))
	store(grstctl, 0x10<<6|1<<5) // empty all that sends
	if !waitFor(grstctl, 1<<5, 0, 10*time.Millisecond) {
		return nil, ErrTimeout
	}
	store(grstctl, 1<<4) // and what receives
	if !waitFor(grstctl, 1<<4, 0, 10*time.Millisecond) {
		return nil, ErrTimeout
	}
	time.Sleep(10 * time.Microsecond)

	// Starting on a cache line keeps other data out of the buffer's lines.
	b := make([]byte, bufSize+cacheLine)
	skip := int(-uintptr(unsafe.Pointer(&b[0])) % cacheLine)
	c := &controller{buf: b[skip : skip+bufSize]}
	change(hprt0, prtWriteClears, prtPower)
	return &Host{bus: c}, nil
}

func resetCore() error {
	const idle, done = 1 << 31, 1 << 29
	failed := errors.New("usb: the controller doesn't reset")
	if !waitFor(grstctl, idle, idle, 100*time.Millisecond) {
		return failed
	}
	change(grstctl, 0, 1)
	// From version 4.20a on, a bit tells the end and the program clears the reset.
	if load(gsnpsid)&0xFFFF >= 0x420A {
		if !waitFor(grstctl, done, done, 100*time.Millisecond) {
			return failed
		}
		change(grstctl, 1, done)
	} else if !waitFor(grstctl, 1, 0, 100*time.Millisecond) {
		return failed
	}
	if !waitFor(grstctl, idle, idle, 100*time.Millisecond) {
		return failed
	}
	time.Sleep(time.Millisecond)
	return nil
}

func (c *controller) resetPort() (Speed, bool, error) {
	if !waitFor(hprt0, prtConnected, prtConnected, time.Second) {
		return 0, false, nil
	}
	time.Sleep(100 * time.Millisecond) // until the plug sits firmly
	change(hprt0, prtWriteClears, prtReset)
	time.Sleep(50 * time.Millisecond)
	change(hprt0, prtWriteClears|prtReset, 0)
	if !waitFor(hprt0, prtEnabled, prtEnabled, 100*time.Millisecond) {
		return 0, false, ErrTimeout
	}
	time.Sleep(20 * time.Millisecond)
	s := Speed(load(hprt0) >> 17 & 3)
	if s > Low {
		return 0, false, ErrBus
	}
	return s, true, nil
}

func (c *controller) transfer(p *pipe, data []byte, timeout time.Duration) (int, error) {
	if p.speed != High && load(hprt0)>>17&3 == uint32(High) {
		return 0, ErrSplit
	}
	total := 0
	for {
		n := min(len(data)-total, len(c.buf))
		got, err := c.chunk(p, data[total:total+n], timeout)
		total += got
		if err != nil || got < n || total == len(data) {
			return total, err
		}
	}
}

// chunk is a transfer that fits in the buffer. The controller cuts it into
// packets and repeats those that the device is too busy for.
func (c *controller) chunk(p *pipe, data []byte, timeout time.Duration) (int, error) {
	packets := max((len(data)+p.maxPacket-1)/p.maxPacket, 1)
	size := len(data)
	if p.in {
		size = packets * p.maxPacket // it stores whole packets only
	}
	start := uintptr(unsafe.Pointer(&c.buf[0]))
	end := start + uintptr(size)
	if p.in {
		dcacheDiscard(start, end)
	} else {
		copy(c.buf, data)
		dcacheClean(start, end)
	}
	char := uint32(p.maxPacket) | uint32(p.ep)<<11 | uint32(p.kind)<<18 | 1<<20 | uint32(p.addr)<<22
	if p.in {
		char |= 1 << 15
	}
	if p.speed == Low {
		char |= 1 << 17
	}
	store(hcint, 0x3FFF)
	store(hcsplt, 0)
	store(hctsiz, p.pid<<29|uint32(packets)<<19|uint32(size))
	store(hcdma, uint32(start))
	store(hcchar, char|chEnable)

	halted := waitFor(hcint, intHalted, intHalted, timeout)
	if !halted {
		store(hcchar, load(hcchar)|chEnable|chDisable)
		if !waitFor(hcint, intHalted, intHalted, 10*time.Millisecond) {
			return 0, errors.New("usb: the controller doesn't stop")
		}
	}
	why, left := load(hcint), load(hctsiz)
	p.pid = left >> 29 & 3
	n := 0
	if p.in {
		n = min(size-int(left&0x7FFFF), len(data))
		dcacheDiscard(start, end)
		copy(data[:n], c.buf)
	}
	switch {
	case why&intDone != 0:
		if !p.in {
			n = size
		}
		return n, nil
	case why&intStall != 0:
		return n, ErrStall
	case !halted:
		return n, ErrTimeout
	}
	return n, ErrBus
}
