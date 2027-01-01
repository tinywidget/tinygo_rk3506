// Package camera receives pictures from a USB camera ("UVC") that sends them
// as JPEG.
package camera

import (
	"bytes"
	"encoding/binary"
)

// Size is a picture size that a camera offers.
type Size struct {
	W, H     int
	Interval int // the shortest time between two pictures, in units of 100 ns

	format, frame uint8
}

// what the descriptors say.
type functions struct {
	control, stream uint8 // interfaces
	terminal        uint8 // the camera itself, or 0
	exposure        bool  // whether the terminal knows "auto-exposure priority"
	sizes           []Size
}

// parse reads a configuration descriptor. It skips what it doesn't know.
func parse(b []byte) (f functions, ok bool) {
	var class, sub, number, format uint8
	for len(b) >= 2 {
		n := int(b[0])
		if n < 2 || n > len(b) {
			break
		}
		d := b[:n]
		b = b[n:]
		switch {
		case d[1] == 4 && n >= 9:
			number, class, sub = d[2], d[5], d[6]
			if class == 14 && sub == 1 {
				f.control = number
			}
		case d[1] != 0x24 || class != 14 || n < 4:
		case sub == 1 && d[2] == 2 && n >= 15 && binary.LittleEndian.Uint16(d[4:]) == 0x0201:
			f.terminal = d[3]
			if size := int(d[14]); size > 0 && n >= 15+size {
				f.exposure = d[15]&4 != 0
			}
		case sub == 2 && d[2] == 6: // MJPEG
			format, f.stream = d[3], number
		case sub == 2 && d[2] == 7 && n >= 26 && format != 0:
			f.sizes = append(f.sizes, Size{
				W: int(binary.LittleEndian.Uint16(d[5:])), H: int(binary.LittleEndian.Uint16(d[7:])),
				Interval: int(binary.LittleEndian.Uint32(d[21:])), format: format, frame: d[3],
			})
		case sub == 2 && (d[2] == 4 || d[2] == 16): // another format
			format = 0
		}
	}
	return f, len(f.sizes) > 0
}

// Stats count what came.
type Stats struct {
	Pictures int
	Damaged  int // not complete, or with errors
	Skipped  int // whole, but another came before Next was called
	Late     int // eighths of a millisecond in which nothing could be received
}

// assembler makes pictures from what arrives.
type assembler struct {
	Stats
	building, ready, held []byte
	isReady               bool
	id                    uint8 // changes with each picture
	begun, bad            bool
}

const maxPicture = 1 << 20

func newAssembler() assembler {
	return assembler{building: make([]byte, 0, maxPicture), ready: make([]byte, 0, maxPicture), held: make([]byte, 0, maxPicture)}
}

// add takes one payload: a header of b[0] bytes, and a part of a picture.
func (a *assembler) add(b []byte, ok bool) {
	if !ok {
		a.bad = true
		return
	}
	if len(b) < 2 || b[0] < 2 || int(b[0]) > len(b) {
		return // nothing in this one
	}
	if id := b[1] & 1; !a.begun || id != a.id {
		a.end()
		if !a.begun {
			a.begun, a.bad = true, true // the first may have started before we did
		}
		a.id = id
	}
	data := b[b[0]:]
	if b[1]&0x40 != 0 || len(a.building)+len(data) > cap(a.building) {
		a.bad = true
	} else {
		a.building = append(a.building, data...)
	}
	if b[1]&2 != 0 {
		a.end()
	}
}

func (a *assembler) end() {
	p := a.building
	if len(p) > 0 {
		tail := p[max(len(p)-64, 0):] // some fill up the last part
		if !a.bad && len(p) > 4 && p[0] == 0xFF && p[1] == 0xD8 && bytes.Contains(tail, []byte{0xFF, 0xD9}) {
			a.Pictures++
			if a.isReady {
				a.Skipped++
			}
			a.building, a.ready, a.isReady = a.ready, p, true
		} else if a.begun {
			a.Damaged++
		}
	}
	a.building, a.bad = a.building[:0], false
}

// take returns the newest picture, or nil if there is none since the last call.
// It stays as it is until the next call.
func (a *assembler) take() []byte {
	if !a.isReady {
		return nil
	}
	a.held, a.ready, a.isReady = a.ready, a.held[:0], false
	return a.held
}
