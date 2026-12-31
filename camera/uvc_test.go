package camera

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParse(t *testing.T) {
	config := unhex(t, "09020000040100"+"80fa"+
		"0904000001"+"0e010005"+ // video control
		"12240201"+"0102000000000000000003"+"1e0000"+ // the camera
		"0904010000"+"0e020000"+ // video streaming
		"0b2406010800010000"+"0000"+ // MJPEG
		"1e240701"+"00"+"8007"+"3804"+"0000533b"+"0000533b"+"cd493f00"+"15160500"+"01"+"15160500"+
		"1e240707"+"00"+"8002"+"e001"+"0000ca08"+"0000ca08"+"4d620900"+"15160500"+"01"+"15160500"+
		"1b240402020000"+"0000000000000000000000000000000000000000"+ // YUY2
		"1e240501"+"00"+"8002"+"e001"+"0000ca08"+"0000ca08"+"00600900"+"15160500"+"01"+"15160500")
	f, ok := parse(config)
	if !ok || f.control != 0 || f.stream != 1 || f.terminal != 1 || !f.exposure {
		t.Errorf("%+v", f)
	}
	want := []Size{{1920, 1080, 333333, 1, 1}, {640, 480, 333333, 1, 7}}
	if len(f.sizes) != 2 || f.sizes[0] != want[0] || f.sizes[1] != want[1] {
		t.Errorf("%+v", f.sizes)
	}
	for n := range config { // damaged ones must not crash it
		parse(config[:n])
		b := bytes.Clone(config)
		b[n] ^= 0xFF
		parse(b)
	}
}

func TestAssemble(t *testing.T) {
	a := newAssembler()
	send := func(id, flags byte, data string) { a.add(append([]byte{2, 0x80 | id | flags}, data...), true) }
	const head, tail = "\xFF\xD8", "\xFF\xD9"
	want := func(what, picture string, s Stats) {
		t.Helper()
		if got := string(a.take()); got != picture || a.Stats != s {
			t.Errorf("%s: %q %+v", what, got, a.Stats)
		}
	}
	send(0, 0, "rest")
	send(0, 2, tail)
	want("the rest of one", "", Stats{Damaged: 1})
	send(1, 0, head+"one")
	want("half of one", "", Stats{Damaged: 1})
	a.add(nil, true)
	send(1, 2, tail)
	want("with an end", head+"one"+tail, Stats{Pictures: 1, Damaged: 1})
	want("again", "", Stats{Pictures: 1, Damaged: 1})
	send(0, 0, head+"two"+tail)
	send(1, 0, head+"thr")
	want("without an end", head+"two"+tail, Stats{Pictures: 2, Damaged: 1})
	a.add(nil, false)
	send(1, 2, "ee"+tail)
	want("with a gap", "", Stats{Pictures: 2, Damaged: 2})
	send(0, 0, head)
	send(0, 0x40|2, tail)
	want("with an error", "", Stats{Pictures: 2, Damaged: 3})
	send(1, 2, head+"a"+tail)
	send(0, 2, head+"b"+tail)
	want("two at once", head+"b"+tail, Stats{Pictures: 4, Damaged: 3, Skipped: 1})
	send(1, 0, head)
	for range maxPicture/60000 + 2 {
		send(1, 0, string(make([]byte, 60000)))
	}
	send(1, 2, tail)
	want("too big", "", Stats{Pictures: 4, Damaged: 4, Skipped: 1})
}
