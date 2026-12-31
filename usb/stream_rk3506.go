//go:build rk3506

package usb

import (
	"errors"
	"runtime/volatile"
	"time"
	"unsafe"
)

// Registers for the lists that the controller works through by itself. They
// are also for channel 1, which only streams use.
const (
	longest = 30 * time.Millisecond // between two calls of Read; a round takes 32

	hflbaddr = dwc2 + 0x41C
	hcchar1  = dwc2 + 0x520
	hcsplt1  = dwc2 + 0x524
	hcint1   = dwc2 + 0x528
	hctsiz1  = dwc2 + 0x530
	hcdma1   = dwc2 + 0x534

	hcfgLists    = 1 << 23         // transfers come from lists
	hcfgSchedule = 1<<26 | 3<<24   // and the schedule is one of 64 frames
	slots        = 256             // of an eighth of a millisecond
	perLine      = cacheLine / 8   // entries in a cache line
	slotWaiting  = uint32(1 << 31) // the controller has yet to do it
	slotFailed   = uint32(3 << 28)
)

// Stream receives from an isochronous endpoint without a break. The controller
// fills a ring of 32 ms by itself, so Read has to be called more often.
//
// While a Stream is open, nothing else can use the bus.
type Stream struct {
	list  []uint32 // two words for each slot: state and address
	bufs  []byte
	size  int // of a slot's data
	step  int // from one slot's data to the next
	char  uint32
	pid   uint32
	next  int // the next slot to read, or -1 while that isn't known
	stale int // the line of slots whose data may be old when it comes, or -1
	read  time.Time
	keep  [][]byte

	Restarts int // how often Read came too late, and data were lost
}

func aligned(size, to int) (b, all []byte) {
	all = make([]byte, size+to)
	skip := int(-uintptr(unsafe.Pointer(&all[0])) % uintptr(to))
	return all[skip : skip+size], all
}

// OpenStream starts to receive. The endpoint's interface has to be set before.
func (d *Device) OpenStream(e Endpoint) (*Stream, error) {
	if e.Type != Isochronous || e.Address&0x80 == 0 || e.MaxPacket == 0 || e.Extra > 2 || d.Speed != High {
		return nil, errEndpoint
	}
	if load(ghwcfg4)>>30&1 == 0 {
		return nil, errors.New("usb: the controller can't work from lists")
	}
	s := &Stream{size: e.MaxPacket * (e.Extra + 1), pid: [3]uint32{pidData0, pidData1, 1}[e.Extra]}
	s.step = (s.size + cacheLine - 1) &^ (cacheLine - 1)
	list, keep := aligned(slots*8, 4096)
	s.list = unsafe.Slice((*uint32)(unsafe.Pointer(&list[0])), slots*2)
	frames, keep2 := aligned(64*4, 4096)
	bufs, keep3 := aligned(slots*s.step, 4096)
	s.bufs, s.keep = bufs, [][]byte{keep, keep2, keep3}

	schedule := unsafe.Slice((*uint32)(unsafe.Pointer(&frames[0])), 64)
	for i := range schedule {
		schedule[i] = 1 << 1 // channel 1 in every frame
	}
	at := uintptr(unsafe.Pointer(&frames[0]))
	dcacheClean(at, at+64*4)
	// Nothing in the cache may be written back over what comes.
	b := uintptr(unsafe.Pointer(&bufs[0]))
	dcacheClean(b, b+uintptr(len(bufs)))
	dcacheDiscard(b, b+uintptr(len(bufs)))

	s.char = uint32(e.MaxPacket) | uint32(e.Address&15)<<11 | 1<<15 | Isochronous<<18 |
		uint32(e.Extra+1)<<20 | uint32(d.Address)<<22
	store(hflbaddr, uint32(at))
	change(hcfg, hcfgSchedule, hcfgLists)
	change(hcfg, 0, hcfgSchedule)
	s.start()
	return s, nil
}

func (s *Stream) start() {
	for i := 0; i < slots; i += perLine {
		s.offer(i)
	}
	s.next, s.stale, s.read = -1, -1, time.Now()
	store(hcint1, 0x3FFF)
	store(hcsplt1, 0)
	store(hctsiz1, s.pid<<29|(slots-1)<<8|0xFF)
	store(hcdma1, uint32(uintptr(unsafe.Pointer(&s.list[0]))))
	store(hcchar1, s.char|chEnable)
}

func (s *Stream) line(i int) (start, end uintptr) {
	start = uintptr(unsafe.Pointer(&s.list[i*2]))
	return start, start + cacheLine
}

// offer gives a cache line of slots, from i on, to the controller.
func (s *Stream) offer(i int) {
	for j := i; j < i+perLine; j++ {
		s.list[j*2+1] = uint32(uintptr(unsafe.Pointer(&s.bufs[j*s.step])))
		volatile.StoreUint32(&s.list[j*2], slotWaiting|uint32(s.size))
	}
	dcacheClean(s.line(i))
}

// begun returns whether the controller has done any of a line's slots.
func (s *Stream) begun(i int) bool {
	dcacheDiscard(s.line(i))
	for j := i; j < i+perLine; j++ {
		if s.state(j)&slotWaiting == 0 {
			return true
		}
	}
	return false
}

func (s *Stream) state(i int) uint32 { return volatile.LoadUint32(&s.list[i*2]) }

// Read calls f with the data of each slot that arrived, in order. ok is false
// for a slot with an error, or for a gap. The data are only valid during the
// call. Read doesn't wait.
func (s *Stream) Read(f func(data []byte, ok bool)) {
	if load(hcint1)&intHalted != 0 { // it came to slots that weren't free yet
		s.Restarts++
		f(nil, false)
		s.start()
		return
	}
	// After a whole round without Read, the order of what is there isn't known.
	now := time.Now()
	if s.next >= 0 && now.Sub(s.read) > longest {
		s.Restarts++
		f(nil, false)
		s.next = -1
		for i := 0; i < slots; i += perLine {
			s.offer(i)
		}
	}
	s.read = now
	if s.next < 0 {
		// The controller goes on where it is, not with slot 0. That is the line
		// with data before one without.
		for i := 0; i < slots; i += perLine {
			after := (i + perLine) % slots
			if s.begun(i) && !s.begun(after) {
				// The line is in use and can't be given back now. When it comes
				// around, a part of it is from this round.
				s.next, s.stale = after, i
				for j := (after + perLine) % slots; j != i; j = (j + perLine) % slots {
					if s.begun(j) {
						s.offer(j)
					}
				}
				return
			}
		}
		return
	}
	// The controller writes to a slot's state when it is done. Give slots back
	// only by whole cache lines, or the two would overwrite each other.
	for range slots / perLine {
		i := s.next
		dcacheDiscard(s.line(i))
		for j := i; j < i+perLine; j++ {
			if s.state(j)&slotWaiting != 0 {
				return
			}
		}
		for j := i; j < i+perLine; j++ {
			st := s.state(j)
			n := s.size - int(st&0xFFF)
			b := s.bufs[j*s.step:][:s.step]
			at := uintptr(unsafe.Pointer(&b[0]))
			dcacheDiscard(at, at+uintptr(s.step))
			f(b[:max(n, 0)], st&slotFailed == 0 && n >= 0 && i != s.stale)
		}
		if i == s.stale {
			s.stale = -1
		}
		s.offer(i)
		s.next = (i + perLine) % slots
	}
}

// Close stops the stream, and the bus is free for other things again.
func (s *Stream) Close() error {
	var err error
	if load(hcchar1)&chEnable != 0 {
		store(hcchar1, load(hcchar1)|chEnable|chDisable)
		if !waitFor(hcint1, intHalted, intHalted, 10*time.Millisecond) {
			err = errors.New("usb: the controller doesn't stop")
		}
	}
	change(hcfg, hcfgLists|hcfgSchedule, 0)
	return err
}
