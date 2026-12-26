package display

import "testing"

// run does what Linux's RGA driver says the hardware does with a command: it
// reads the source line by line, and steps through the target in the
// direction that the turn gives. Addresses count from 0 in both pictures.
func run(t *testing.T, c *[32]uint32, to, from []uint16) {
	sw, sh := int(c[rgaSrcAct]&0x1FFF)+1, int(c[rgaSrcAct]>>16)+1
	dw, dh := int(c[rgaDstAct]&0x1FFF)+1, int(c[rgaDstAct]>>16)+1
	if dw != sh || dh != sw {
		t.Fatalf("source %dx%d, target %dx%d: that would scale", sw, sh, dw, dh)
	}
	sv, dv := int(c[rgaSrcVir])*2, int(c[rgaDstVir])*2
	right, down := dv, -1 // a quarter turn clockwise
	if c[rgaSrcInfo]>>10&3 == 3 {
		right, down = -dv, 1
	}
	for y := range sh {
		for x := range sw {
			to[int(c[rgaDstBase]/2)+x*right+y*down] = from[int(c[rgaSrcBase]/2)+y*sv+x]
		}
	}
}

func TestTurnCommand(t *testing.T) {
	const w, h = 480, 800
	from := make([]uint16, w*h)
	for i := range from {
		from[i] = uint16(i%65521) + 1
	}
	for _, r := range [...][4]int{{0, 0, w, h}, {0, 0, 8, 8}, {8, 16, 24, 48}, {472, 792, 480, 800}, {200, 0, 280, 800}} {
		for _, leftUp := range [...]bool{false, true} {
			var c [32]uint32
			to := make([]uint16, w*h)
			first, end := rgaTurn(&c, 0, 0, w, h, r[0], r[1], r[2], r[3], leftUp)
			run(t, &c, to, from)
			for y := range h {
				for x := range w {
					at := x*h + h - 1 - y
					if leftUp {
						at = (w-1-x)*h + y
					}
					var want uint16
					if x >= r[0] && x < r[2] && y >= r[1] && y < r[3] {
						want = from[y*w+x]
						if at/h < first || at/h >= end {
							t.Fatalf("%v %v: line %d is outside %d-%d", r, leftUp, at/h, first, end)
						}
					}
					if to[at] != want {
						t.Fatalf("%v %v: pixel %d,%d is %d, want %d", r, leftUp, x, y, to[at], want)
					}
				}
			}
		}
	}
}
