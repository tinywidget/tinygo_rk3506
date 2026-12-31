package jpeg

import (
	"bytes"
	"image"
	"image/color"
	std "image/jpeg"
	"testing"
)

func picture(t *testing.T, w, h, seed int) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.Set(x, y, color.RGBA{uint8(x*3 + seed), uint8(y*5 ^ x), uint8(x * y / 9), 255})
		}
	}
	var b bytes.Buffer
	if err := std.Encode(&b, m, &std.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// It has to give the same as Go's own, also after a damaged picture or one of
// another size.
func TestSame(t *testing.T) {
	var d Decoder
	for i, size := range [][2]int{{64, 48}, {64, 48}, {33, 17}, {64, 48}, {64, 48}} {
		file := picture(t, size[0], size[1], i*40)
		if i == 3 {
			if _, err := d.Decode(bytes.NewReader(file[:len(file)/2])); err == nil {
				t.Error("half a picture")
			}
		}
		want, err := std.Decode(bytes.NewReader(file))
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.Decode(bytes.NewReader(file))
		if err != nil {
			t.Fatal(err)
		}
		a, b := want.(*image.YCbCr), got.(*image.YCbCr)
		if a.Rect != b.Rect || !bytes.Equal(a.Y, b.Y) || !bytes.Equal(a.Cb, b.Cb) || !bytes.Equal(a.Cr, b.Cr) {
			t.Error("picture", i, "is different")
		}
	}
}

func TestMemory(t *testing.T) {
	var d Decoder
	file := picture(t, 640, 480, 0)
	r := bytes.NewReader(nil)
	if n := testing.AllocsPerRun(20, func() {
		r.Reset(file)
		if _, err := d.Decode(r); err != nil {
			t.Fatal(err)
		}
	}); n > 1 { // a small one
		t.Error(n, "allocations for each picture")
	}
}
