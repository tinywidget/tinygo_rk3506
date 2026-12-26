package aic8800

import (
	"bytes"
	"testing"
	"time"

	"tinygo_rk3506/usb"
)

// fakeChip answers memory reads with a debug text in front, on the second
// endpoint.
type fakeChip struct {
	t       *testing.T
	pending []byte
	sent    []byte
}

func (f *fakeChip) Send(e usb.Endpoint, data []byte, _ time.Duration) error {
	f.sent = bytes.Clone(data)
	addr := data[16:20]
	f.pending = append(f.pending, 5, 0, 0x13, 0, 'h', 'e', 'l', 'l', 'o', 0, 0, 0)
	f.pending = append(f.pending, 20, 0, 0x11, 0, 0x01, 0x04, 100, 0, 1, 0, 8, 0, 0xEF, 0xBE, 0xAD, 0xDE)
	f.pending = append(f.pending, addr...)
	f.pending = append(f.pending, 0x01, 0x32, 0x07, 0)
	return nil
}

func (f *fakeChip) Receive(e usb.Endpoint, data []byte, _ time.Duration) (int, error) {
	if e.Address != 0x82 || f.pending == nil {
		return 0, usb.ErrTimeout
	}
	n := copy(data, f.pending)
	f.pending = nil
	return n, nil
}

func TestID(t *testing.T) {
	f := &fakeChip{t: t}
	c := &Chip{link: f, buf: make([]byte, 1024),
		out: usb.Endpoint{Address: 2, Type: usb.Bulk, MaxPacket: 512},
		in:  []usb.Endpoint{{Address: 0x81, MaxPacket: 512}, {Address: 0x82, MaxPacket: 512}}}
	chip, rom, err := c.ID()
	if err != nil || chip != 7 || rom != 1 {
		t.Fatal(chip, rom, err)
	}
	// The message that the Linux driver sends for this.
	want := []byte{16, 0, 0x11, 0, 0, 0, 0, 0, 0, 4, 1, 0, 100, 0, 4, 0, 0x20, 0, 0, 0}
	if !bytes.Equal(f.sent, want) {
		t.Errorf("sent % x, want % x", f.sent, want)
	}
}

func TestMessagesDamaged(t *testing.T) {
	long := []byte{12, 0, 0x11, 0, 1, 4, 0, 0, 0, 0, 200, 0, 0, 0, 0, 0}
	cut := []byte{40, 0, 0x11, 0, 1, 4}
	none := func(id uint16, param []byte) { t.Error("message", id, param) }
	for _, b := range [][]byte{long, cut} {
		if err := messages(b, none); err == nil {
			t.Errorf("% x: no error", b)
		}
	}
	if err := messages([]byte{1, 2}, none); err != nil {
		t.Error(err)
	}
}
