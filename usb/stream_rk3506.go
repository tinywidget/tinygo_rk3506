//go:build rk3506

package usb

import (
	"errors"
	"runtime/volatile"
	"time"
	"unsafe"

	"tinygo_rk3506/irq"
)

const (
	number = 32 + 79 // of the controller's interrupt

	intFrame = 1 << 3      // in gintsts: the next eighth of a millisecond began
	frames   = 0x3FFF      // hfnum counts up to here
	pieces   = 512         // that can wait for Read; a power of two
	gap      = 0xFFFF      // in place of a piece: something was missed
	damaged  = 1 << 31     // in filled, beside the piece's number and size
	first    = dwc2 + 0x20 // channel 1
)

// Stream receives from an isochronous endpoint without a break: the device
// sends up to three packets every eighth of a millisecond, and only once.
//
// Two channels take turns, because one has to be ready before the other is
// done. That is the work of an interrupt handler. What it has received waits
// for Read.
type Stream struct {
	dev        *Device
	size, step int // of a piece, and from one to the next
	char, tsiz uint32
	bufs       []byte
	keep       []byte

	// Rings, each with one side in the handler and one in Read. The counts
	// only grow.
	free                [pieces]uint16
	filled              [pieces * 2]uint32
	freeIn, freeOut     volatile.Register32
	filledIn, filledOut volatile.Register32

	// Of the handler.
	last  uint32
	armed [2]bool // the channels for even and odd frames
	piece [2]int  // what they fill, or -1
	full  bool
	lost  volatile.Register32
}

var current *Stream

// OpenStream starts to receive. The endpoint's interface has to be set before.
// There can be one Stream at a time.
func (d *Device) OpenStream(e Endpoint) (*Stream, error) {
	if e.Type != Isochronous || e.Address&0x80 == 0 || e.MaxPacket == 0 || e.Extra > 2 || d.Speed != High {
		return nil, errEndpoint
	}
	if d.gone {
		return nil, ErrGone
	}
	if current != nil && current.dev.gone { // and nobody closed it
		if err := current.Close(); err != nil {
			return nil, err
		}
	}
	if current != nil {
		return nil, errors.New("usb: there is a stream already")
	}
	s := &Stream{dev: d, size: e.MaxPacket * (e.Extra + 1)}
	s.step = (s.size + cacheLine - 1) &^ (cacheLine - 1)
	s.bufs, s.keep = aligned(pieces*s.step, cacheLine)
	// Nothing in the cache may be written back over what comes.
	b := uintptr(unsafe.Pointer(&s.bufs[0]))
	dcacheClean(b, b+uintptr(len(s.bufs)))
	for i := range s.free {
		s.free[i] = uint16(i)
	}
	s.freeIn.Set(pieces)
	s.piece = [2]int{-1, -1}
	s.char = uint32(e.MaxPacket) | uint32(e.Address&15)<<11 | 1<<15 | Isochronous<<18 |
		uint32(e.Extra+1)<<20 | uint32(d.Address)<<22
	s.tsiz = [3]uint32{pidData0, pidData1, 1}[e.Extra]<<29 | uint32(e.Extra+1)<<19 | uint32(s.size)
	s.last = load(hfnum) & frames
	current = s
	irq.Handle(number, frame)
	store(gintsts, intFrame)
	store(gintmsk, intFrame)
	change(gahbcfg, 0, 1)
	return s, nil
}

// frame is called at the start of each eighth of a millisecond.
func frame() {
	store(gintsts, intFrame)
	s := current
	if s == nil {
		return
	}
	now := load(hfnum) & frames
	passed := (now - s.last) & frames
	if passed == 0 {
		return
	}
	// One channel is busy with this frame. The other had the one before and
	// gets the next.
	next := (now + 1) & 1
	if passed > 1 { // the handler came too late, and both are done
		s.collect(s.last & 1)
		s.collect((s.last + 1) & 1)
		s.lost.Set(s.lost.Get() + passed - 1)
		s.push(gap | damaged)
	} else {
		s.collect(next)
	}
	s.last = now

	if s.piece[next] < 0 {
		out := s.freeOut.Get()
		if out == s.freeIn.Get() { // Read wasn't called for too long
			s.lost.Set(s.lost.Get() + 1)
			if !s.full {
				s.full = true
				s.push(gap | damaged)
			}
			return
		}
		s.piece[next] = int(s.free[out%pieces])
		s.freeOut.Set(out + 1)
		s.full = false
	}
	ch := first + uintptr(next)*0x20
	store(ch+hcint, 0x3FFF)
	store(ch+hcsplt, 0)
	store(ch+hctsiz, s.tsiz)
	store(ch+hcdma, uint32(uintptr(unsafe.Pointer(&s.bufs[s.piece[next]*s.step]))))
	store(ch+hcchar, s.char|next*chOddFrame|chEnable)
	s.armed[next] = true
}

// collect takes what a channel has received. If that is nothing, the channel
// keeps its piece.
func (s *Stream) collect(which uint32) {
	if !s.armed[which] {
		return
	}
	s.armed[which] = false
	ch := first + uintptr(which)*0x20
	why := load(ch + hcint)
	if why&intHalted == 0 {
		store(ch+hcchar, load(ch+hcchar)|chEnable|chDisable)
		for i := 0; i < 100 && load(ch+hcint)&intHalted == 0; i++ {
		}
		s.push(gap | damaged)
		return
	}
	n := max(s.size-int(load(ch+hctsiz)&0x7FFFF), 0)
	entry := uint32(s.piece[which]) | uint32(n)<<16
	if why&intDone == 0 {
		entry |= damaged
	} else if n == 0 {
		return
	}
	s.piece[which] = -1
	s.push(entry)
}

func (s *Stream) push(entry uint32) {
	in := s.filledIn.Get()
	if in-s.filledOut.Get() < uint32(len(s.filled)) {
		volatile.StoreUint32(&s.filled[in%uint32(len(s.filled))], entry)
		s.filledIn.Set(in + 1)
	}
}

// Read calls f with each piece that arrived, in order. ok is false for one
// with an error, or for a gap. The data are only valid during the call. Read
// doesn't wait.
func (s *Stream) Read(f func(data []byte, ok bool)) {
	for {
		out := s.filledOut.Get()
		if out == s.filledIn.Get() {
			return
		}
		entry := volatile.LoadUint32(&s.filled[out%uint32(len(s.filled))])
		s.filledOut.Set(out + 1)
		i := int(entry & 0xFFFF)
		if i == gap {
			f(nil, false)
			continue
		}
		b := s.bufs[i*s.step:][:s.step]
		at := uintptr(unsafe.Pointer(&b[0]))
		dcacheDiscard(at, at+uintptr(s.step))
		f(b[:entry>>16&0x7FFF], entry&damaged == 0)
		in := s.freeIn.Get()
		s.free[in%pieces] = uint16(i)
		s.freeIn.Set(in + 1)
	}
}

// Lost is how many eighths of a millisecond passed without receiving.
func (s *Stream) Lost() int { return int(s.lost.Get()) }

// Close stops the stream.
func (s *Stream) Close() error {
	if current != s {
		return nil
	}
	store(gintmsk, 0)
	current = nil
	time.Sleep(time.Millisecond) // both channels are done
	for ch := first; ch <= first+0x20; ch += 0x20 {
		if load(ch+hcchar)&chEnable == 0 {
			continue
		}
		store(ch+hcchar, load(ch+hcchar)|chEnable|chDisable)
		if !waitFor(ch+hcint, intHalted, intHalted, 10*time.Millisecond) {
			return errors.New("usb: the controller doesn't stop")
		}
	}
	return nil
}
