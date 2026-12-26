// Command displaytest shows a test pattern: eight colour bars, a grey ramp, a
// white line around the edge, red, green and blue corners, and a moving square.
//
// Top left should be red, top right green, bottom left blue. The bars are
// white, yellow, cyan, green, magenta, red, blue, black.
package main

import (
	"time"

	"tinygo_rk3506/display"
)

func rgb(r, g, b int) uint16 { return uint16(r>>3<<11 | g>>2<<5 | b>>3) }

func main() {
	d, err := display.Open()
	if err != nil {
		println(err.Error())
		return
	}
	println("screen", d.W, "x", d.H)

	pattern := make([]uint16, d.W*d.H)
	rect := func(p []uint16, x0, y0, w, h int, c uint16) {
		for y := y0; y < y0+h; y++ {
			line := p[y*d.W+x0:][:w]
			for i := range line {
				line[i] = c
			}
		}
	}
	bars := [8]uint16{0xFFFF, 0xFFE0, 0x07FF, 0x07E0, 0xF81F, 0xF800, 0x001F, 0}
	for i, c := range bars {
		rect(pattern, i*d.W/8, 0, d.W/8, d.H*3/4, c)
	}
	for x := 0; x < d.W; x++ {
		v := x * 255 / (d.W - 1)
		rect(pattern, x, d.H*3/4, 1, d.H-d.H*3/4, rgb(v, v, v))
	}
	rect(pattern, 0, 0, 40, 40, 0xF800)
	rect(pattern, d.W-40, 0, 40, 40, 0x07E0)
	rect(pattern, 0, d.H-40, 40, 40, 0x001F)
	rect(pattern, 0, 0, d.W, 1, 0xFFFF)
	rect(pattern, 0, d.H-1, d.W, 1, 0xFFFF)
	rect(pattern, 0, 0, 1, d.H, 0xFFFF)
	rect(pattern, d.W-1, 0, 1, d.H, 0xFFFF)

	const size = 80
	x, y, dx, dy := 100, 100, 4, 3
	frames, since := 0, time.Now()
	var busy time.Duration
	for {
		t := time.Now()
		copy(d.Frame(), pattern)
		rect(d.Frame(), x, y, size, size, rgb(255, 128, 0))
		busy += time.Since(t)
		if err := d.Show(); err != nil {
			println(err.Error())
			return
		}
		if x+dx < 0 || x+dx+size > d.W {
			dx = -dx
		}
		if y+dy < 0 || y+dy+size > d.H {
			dy = -dy
		}
		x, y = x+dx, y+dy
		time.Sleep(100 * time.Microsecond) // lets Ctrl-C through
		if frames++; frames == 120 {
			took := time.Since(since)
			println("frames per second x10:", int(1200*time.Second/took), "drawing us per frame:", int(busy.Microseconds()/120))
			frames, since, busy = 0, time.Now(), 0
		}
	}
}
