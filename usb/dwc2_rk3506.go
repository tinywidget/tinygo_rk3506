//go:build rk3506

package usb

import (
	"errors"
	"runtime/volatile"
	"sync"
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
	hfnum     = dwc2 + 0x408
	hprt0     = dwc2 + 0x440
	pcgctl    = dwc2 + 0xE00

	// Channel 0. The next ones are 0x20 apart.
	hcchar = 0x500
	hcsplt = 0x504
	hcint  = 0x508
	hctsiz = 0x510
	hcdma  = 0x514

	prtConnected = 1 << 0
	prtEnabled   = 1 << 2
	prtReset     = 1 << 8
	prtPower     = 1 << 12
	// Writing 1 to these clears them, and for prtEnabled turns the port off.
	prtWriteClears = 1<<1 | prtEnabled | 1<<3 | 1<<5

	chEnable   = 1 << 31
	chDisable  = 1 << 30
	chOddFrame = 1 << 29

	splitOn       = 1 << 31
	splitComplete = 1 << 16 // ask for the result
	splitWhole    = 3 << 14 // the packet isn't in parts

	intDone    = 1 << 0
	intHalted  = 1 << 1
	intStall   = 1 << 3
	intNAK     = 1 << 4
	intACK     = 1 << 5
	intNYET    = 1 << 6
	intError   = 1 << 7
	intOverrun = 1 << 9  // the frame was over too soon
	intToggle  = 1 << 10 // the packet had come before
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

// Each transfer has one of the controller's channels to itself, and so they
// don't wait for each other. Channels 1 and 2 are for a Stream.
const transfers = 4 // at the same time

type channel struct {
	base uintptr // what the registers' numbers count from
	buf  []byte  // the controller reads and writes only this
	busy bool
}

type controller struct {
	channels [transfers]channel
	split    sync.Mutex // held during a packet through a hub's translator, which has little room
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

	c := new(controller)
	if n := load(ghwcfg2)>>14&15 + 1; n < transfers+2 {
		return nil, errors.New("usb: the controller has too few channels")
	}
	for i := range c.channels {
		n := i
		if n > 0 {
			n += 2
		}
		// Starting on a cache line keeps other data out of the buffer's lines.
		b, _ := aligned(bufSize, cacheLine)
		c.channels[i] = channel{base: dwc2 + uintptr(n)*0x20, buf: b}
	}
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

// aligned returns memory that starts at a multiple of to. Keep all as long as
// only the controller uses b.
func aligned(size, to int) (b, all []byte) {
	all = make([]byte, size+to)
	skip := int(-uintptr(unsafe.Pointer(&all[0])) % uintptr(to))
	return all[skip : skip+size], all
}

// take waits for a free channel.
func (c *controller) take() *channel {
	for ; ; time.Sleep(20 * time.Microsecond) {
		for i := range c.channels {
			if ch := &c.channels[i]; !ch.busy {
				ch.busy = true
				return ch
			}
		}
	}
}

func (c *controller) transfer(p *pipe, data []byte, timeout time.Duration) (int, error) {
	ch := c.take()
	defer func() { ch.busy = false }()
	if p.hub != 0 {
		return c.throughHub(ch, p, data, timeout)
	}
	most := len(ch.buf)
	if p.kind == Interrupt {
		most = p.maxPacket // one at a time, because the device may be busy after each
	}
	total := 0
	for start := time.Now(); ; {
		n := min(len(data)-total, most)
		got, err := ch.chunk(p, data[total:total+n], timeout)
		total += got
		if err == ErrNothing && total > 0 && time.Since(start) < timeout {
			time.Sleep(200 * time.Microsecond)
			continue // the rest is still to come
		}
		if err != nil || got < n || total == len(data) {
			return total, err
		}
	}
}

// start starts a channel with what is in its buffer.
func (ch *channel) start(p *pipe, kind uint8, split uint32, packets, size int) {
	char := uint32(p.maxPacket) | uint32(p.ep)<<11 | uint32(kind)<<18 | 1<<20 | uint32(p.addr)<<22
	if p.in {
		char |= 1 << 15
	}
	if p.speed == Low {
		char |= 1 << 17
	}
	if kind == Interrupt && load(hfnum)&1 == 0 { // in the next frame
		char |= chOddFrame
	}
	store(ch.base+hcint, 0x3FFF)
	store(ch.base+hcsplt, split)
	store(ch.base+hctsiz, p.pid<<29|uint32(packets)<<19|uint32(size))
	store(ch.base+hcdma, uint32(uintptr(unsafe.Pointer(&ch.buf[0]))))
	store(ch.base+hcchar, char|chEnable)
}

// finish waits until the channel is done. If it takes too long, it stops it.
func (ch *channel) finish(timeout time.Duration) (inTime bool, err error) {
	if waitFor(ch.base+hcint, intHalted, intHalted, timeout) {
		return true, nil
	}
	store(ch.base+hcchar, load(ch.base+hcchar)|chEnable|chDisable)
	if !waitFor(ch.base+hcint, intHalted, intHalted, 10*time.Millisecond) {
		return false, errors.New("usb: the controller doesn't stop")
	}
	return false, nil
}

// put and get move data to and from the channel's buffer, and get it ready.
func (ch *channel) put(p *pipe, data []byte, size int) {
	start := uintptr(unsafe.Pointer(&ch.buf[0]))
	if p.in {
		dcacheDiscard(start, start+uintptr(size))
	} else {
		copy(ch.buf, data)
		dcacheClean(start, start+uintptr(size))
	}
}

func (ch *channel) get(data []byte, size int) {
	start := uintptr(unsafe.Pointer(&ch.buf[0]))
	dcacheDiscard(start, start+uintptr(size))
	copy(data, ch.buf)
}

// chunk is a transfer that fits in the buffer. The controller cuts it into
// packets and, except for interrupt transfers, repeats those that the device is
// too busy for.
func (ch *channel) chunk(p *pipe, data []byte, timeout time.Duration) (int, error) {
	packets := max((len(data)+p.maxPacket-1)/p.maxPacket, 1)
	size := len(data)
	if p.in {
		size = packets * p.maxPacket // it stores whole packets only
	}
	ch.put(p, data, size)
	ch.start(p, p.kind, 0, packets, size)
	inTime, err := ch.finish(timeout)
	if err != nil {
		return 0, err
	}
	why, left := load(ch.base+hcint), load(ch.base+hctsiz)
	nothing := p.kind == Interrupt && why&intDone == 0 && (!inTime || why&(intNAK|intOverrun|intToggle) != 0)
	if nothing {
		return 0, ErrNothing
	}
	p.pid = left >> 29 & 3
	n := 0
	if p.in {
		n = min(size-int(left&0x7FFFF), len(data))
		ch.get(data[:n], size)
	}
	switch {
	case why&intDone != 0:
		if !p.in {
			n = size
		}
		return n, nil
	case why&intStall != 0:
		return n, ErrStall
	case !inTime:
		return n, ErrTimeout
	}
	return n, ErrBus
}

// throughHub is transfer for a device that is slower than the hub it is at.
// The hub has a translator, which takes a packet and gives the result later.
func (c *controller) throughHub(ch *channel, p *pipe, data []byte, timeout time.Duration) (int, error) {
	total := 0
	for start := time.Now(); ; {
		n := min(len(data)-total, p.maxPacket)
		got, err := c.splitPacket(ch, p, data[total:total+n])
		total += got
		if err == ErrNothing {
			if p.kind == Interrupt && total == 0 {
				return 0, err
			}
			if time.Since(start) > timeout {
				return total, ErrTimeout
			}
			time.Sleep(200 * time.Microsecond)
			continue
		}
		if err == nil {
			p.pid ^= pidData1
		}
		if err != nil || got < p.maxPacket || total == len(data) {
			return total, err
		}
	}
}

// splitPacket sends or receives one packet. ErrNothing means that the device
// or the hub is busy.
//
// Interrupt transfers go as if they were others: the packets to the device are
// the same, but the hub keeps the result until it is asked. For real ones, it
// throws it away after a fraction of a millisecond.
func (c *controller) splitPacket(ch *channel, p *pipe, data []byte) (int, error) {
	c.split.Lock()
	defer c.split.Unlock()
	kind := uint8(Bulk)
	if p.kind == Control || p.speed == Low { // slow devices have no bulk transfers
		kind = Control
	}
	size := len(data)
	if p.in {
		size = p.maxPacket
	}
	split := splitOn | splitWhole | uint32(p.hub)<<7 | uint32(p.port)
	ch.put(p, data, size)
	for start, failed := time.Now(), 0; ; {
		ch.start(p, kind, split, 1, size)
		inTime, err := ch.finish(5 * time.Millisecond)
		if err != nil {
			return 0, err
		}
		why := load(ch.base + hcint)
		switch {
		case why&intStall != 0:
			return 0, ErrStall
		case why&(intNAK|intToggle) != 0 && why&intDone == 0:
			return 0, ErrNothing
		case why&intError != 0:
			// Asking for the result again is safe. Sending again isn't.
			if failed++; failed == 3 || split&splitComplete == 0 {
				return 0, ErrBus
			}
		case split&splitComplete == 0:
			if why&intACK == 0 || !inTime {
				return 0, ErrBus
			}
			split |= splitComplete // the hub has it
			if !p.in {
				size = 0
			}
		case why&intDone != 0:
			if !p.in {
				return len(data), nil
			}
			n := min(size-int(load(ch.base+hctsiz)&0x7FFFF), len(data))
			ch.get(data[:n], size)
			return n, nil
		case why&intNYET == 0:
			return 0, ErrBus
		}
		if time.Since(start) > 30*time.Millisecond {
			return 0, ErrBus
		}
		time.Sleep(30 * time.Microsecond)
	}
}
