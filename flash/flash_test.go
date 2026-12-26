package flash

import (
	"bytes"
	"testing"
)

// fakeChip has two blocks. It answers as the W25N02KV's data sheet says.
type fakeChip struct {
	t       *testing.T
	pages   [2 * PagesPerBlock][PageSize + 1]byte // the last byte: the bad mark
	buf     [PageSize + 1]byte
	regs    map[uint32]byte
	enabled bool
	busy    int  // for how many looks at the status
	stuck   bool // stays busy
	status  byte // added to the status, for failures
	id      []byte
}

func newFake(t *testing.T) *fakeChip {
	f := &fakeChip{t: t, regs: map[uint32]byte{regLock: 0x7C}, id: []byte{0xEF, 0xAA, 0x22}}
	for i := range f.pages {
		for j := range f.pages[i] {
			f.pages[i][j] = 0xFF
		}
	}
	return f
}

func (f *fakeChip) do(o op) error {
	if f.busy > 0 && !(o.code == cmdGet && o.addr == regStatus) {
		f.t.Errorf("command %#x while the chip is busy", o.code)
	}
	needs := func(what bool, s string) {
		if !what {
			f.t.Errorf("command %#x: %s", o.code, s)
		}
	}
	switch o.code {
	case cmdGet:
		o.in[0] = f.regs[o.addr]
		if o.addr == regStatus {
			o.in[0] = f.status
			if f.busy > 0 || f.stuck {
				f.busy = max(f.busy-1, 0)
				o.in[0] |= statusBusy
			}
		}
	case cmdSet:
		f.regs[o.addr] = o.out[0]
	case cmdID:
		copy(o.in, f.id)
	case cmdLoad:
		needs(f.regs[regConfig]&configECC != 0, "ECC is off")
		f.buf, f.busy = f.pages[o.addr], 3
	case cmdFetch:
		copy(o.in, f.buf[o.addr>>8:])
	case cmdEnable:
		f.enabled = true
	case cmdErase:
		needs(f.enabled && f.regs[regLock] == 0, "locked")
		needs(o.addr%PagesPerBlock == 0, "not a block's first page")
		for i := range PagesPerBlock {
			for j := range f.pages[0] {
				f.pages[int(o.addr)+i][j] = 0xFF
			}
		}
		f.enabled, f.busy = false, 3
	case cmdFill:
		needs(f.enabled, "locked")
		for i := range f.buf {
			f.buf[i] = 0xFF
		}
		copy(f.buf[o.addr:], o.out)
	case cmdProgram:
		needs(f.enabled && f.regs[regLock] == 0, "locked")
		for i := range f.buf {
			f.pages[o.addr][i] &= f.buf[i]
		}
		f.enabled, f.busy = false, 3
	default:
		f.t.Errorf("unknown command %#x", o.code)
	}
	return nil
}

func TestWriteReadErase(t *testing.T) {
	f := newFake(t)
	c, err := open(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Write(PagesPerBlock+2, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 8)
	if err := c.Read(PagesPerBlock+2, got); err != nil || string(got) != "hello\xff\xff\xff" {
		t.Errorf("read %q, %v", got, err)
	}
	if c.page != [PageSize]byte{} {
		t.Error("what was written is still in memory")
	}
	if err := c.Erase(0); err != nil || f.pages[PagesPerBlock+2][0] != 'h' {
		t.Error("the wrong block was erased", err)
	}
	if err := c.Erase(1); err != nil {
		t.Fatal(err)
	}
	if err := c.Read(PagesPerBlock+2, got); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{0xFF}, 8)) {
		t.Errorf("after the erase: %q, %v", got, err)
	}
}

func TestBadBlockStays(t *testing.T) {
	f := newFake(t)
	c, _ := open(f)
	f.pages[PagesPerBlock][PageSize] = 0
	f.pages[PagesPerBlock][0] = 7
	if bad, err := c.Bad(1); !bad || err != nil {
		t.Error("not seen as bad", err)
	}
	if bad, err := c.Bad(0); bad || err != nil {
		t.Error("a good block is seen as bad", err)
	}
	if c.Erase(1) != errErase || f.pages[PagesPerBlock][0] != 7 {
		t.Error("a bad block was erased")
	}
}

func TestFailures(t *testing.T) {
	f := newFake(t)
	c, _ := open(f)
	f.status = statusDamaged
	if err := c.Read(0, make([]byte, 4)); err != ErrDamaged {
		t.Error("damaged page:", err)
	}
	for _, s := range []byte{0, 1 << 4, 3 << 4} { // fine, or corrected
		f.status = s
		if err := c.Read(0, make([]byte, 4)); err != nil {
			t.Error(s, err)
		}
	}
	f.status = statusWriteError
	if err := c.Write(0, nil); err != errWrite {
		t.Error("failed write:", err)
	}
	f.status = statusEraseError
	if err := c.Erase(0); err != errErase {
		t.Error("failed erase:", err)
	}
	f.status = 0
	for _, err := range []error{
		c.Erase(-1), c.Erase(Blocks), c.Write(Blocks*PagesPerBlock, nil), c.Read(-1, nil),
		c.Write(0, make([]byte, PageSize+1)),
	} {
		if err != errAddress {
			t.Error("bad address:", err)
		}
	}
	f.stuck = true
	if err := c.Read(0, nil); err != errBusy {
		t.Error("stuck chip:", err)
	}
	f = newFake(t)
	f.id = []byte{0xEF, 0xAA, 0x21}
	if _, err := open(f); err == nil {
		t.Error("took another chip")
	}
}
