//go:build rk3506

// Command touchtest draws where you touch and prints the coordinates. The red
// square is at 0, 0.
package main

import (
	"time"

	"tinygo_rk3506/display"
)

func main() {
	d, err := display.Open()
	if err != nil {
		println("FAIL", err.Error())
		return
	}
	// How long the chip takes, and how long the program does.
	var asking time.Duration
	answers, fails := 0, 0
	for start := time.Now(); time.Since(start) < time.Second; {
		t := time.Now()
		before := d.TouchAnswers()
		if _, _, _, err := d.Touch(); err != nil {
			fails++
		}
		if d.TouchAnswers() != before {
			answers++
			asking += time.Since(t)
		}
	}
	println("answers a second", answers, "failed", fails, "us of our time each", int(asking.Microseconds())/max(answers, 1))
	println("touch the red square, then the green one")
	var last [2]int
	for {
		x, y, down, err := d.Touch()
		if err != nil {
			println("touch:", err.Error())
		}
		if now := [2]int{x, y}; down && now != last {
			println("touch at", x, y)
			last = now
		}
		pix := d.Frame()
		clear(pix)
		box := func(cx, cy, r int, c uint16) {
			for py := max(cy-r, 0); py < min(cy+r, d.H); py++ {
				for px := max(cx-r, 0); px < min(cx+r, d.W); px++ {
					pix[py*d.W+px] = c
				}
			}
		}
		box(0, 0, 80, 0xF800)
		box(d.W, 0, 80, 0x07E0)
		if down {
			box(x, y, 20, 0xFFFF)
		}
		if err := d.Show(); err != nil {
			println("FAIL", err.Error())
			return
		}
	}
}
