// Command memtest checks memcpy, memmove and memset for all small sizes,
// alignments and overlaps, and display.Turn, and measures them.
package main

import (
	"time"
	"unsafe"

	"tinygo_rk3506/display"
)

//go:linkname memmove memmove
func memmove(dst, src unsafe.Pointer, n uintptr) unsafe.Pointer

//go:linkname memcpy memcpy
func memcpy(dst, src unsafe.Pointer, n uintptr) unsafe.Pointer

//go:linkname memset memset
func memset(dst unsafe.Pointer, c int32, n uintptr) unsafe.Pointer

const room = 768

var got, want, from [room]byte

func fill() {
	for i := range got {
		v := byte(i*7 + i>>8*13 + 1)
		got[i], want[i], from[i] = v, v, v^0x55
	}
}

func check(what string, a, b, n int) int {
	for i := range got {
		if got[i] != want[i] {
			println("WRONG", what, "to", a, "from", b, "size", n, "at", i)
			return 1
		}
	}
	return 0
}

func main() {
	bad, tests := 0, 0
	for n := 0; n <= 200; n++ {
		for a := 0; a < 17; a++ {
			for b := 0; b < 17; b++ {
				fill()
				for i := range n {
					want[64+a+i] = from[64+b+i]
				}
				if memcpy(unsafe.Pointer(&got[64+a]), unsafe.Pointer(&from[64+b]), uintptr(n)) != unsafe.Pointer(&got[64+a]) {
					bad++
				}
				bad += check("memcpy", a, b, n)
				tests++
			}
			for _, d := range [...]int{-130, -65, -33, -32, -31, -17, -16, -5, -1, 0, 1, 3, 16, 17, 31, 32, 33, 64, 65, 130} {
				fill()
				to := 200 + a
				for i := range n {
					want[to+i] = byte((to+d+i)*7 + (to+d+i)>>8*13 + 1)
				}
				if memmove(unsafe.Pointer(&got[to]), unsafe.Pointer(&got[to+d]), uintptr(n)) != unsafe.Pointer(&got[to]) {
					bad++
				}
				bad += check("memmove", a, d, n)
				tests++
			}
			fill()
			for i := range n {
				want[64+a+i] = 0xC3
			}
			if memset(unsafe.Pointer(&got[64+a]), 0x1C3, uintptr(n)) != unsafe.Pointer(&got[64+a]) {
				bad++
			}
			bad += check("memset", a, 0, n)
			tests++
		}
	}
	println("tests", tests, "wrong", bad)

	bad = turnTest()
	println("turn: wrong", bad)

	x, y := make([]byte, 768000), make([]byte, 768000)
	speed := func(what string, f func()) {
		f()
		t := time.Now()
		for range 10 {
			f()
		}
		println(what, "768000 bytes, us:", int(time.Since(t).Microseconds())/10)
	}
	speed("copy", func() { copy(x, y) })
	speed("copy, 2 off", func() { copy(x[:767990], y[2:]) })
	speed("copy down by 960", func() { copy(x, x[960:]) })
	speed("copy up by 960", func() { copy(x[960:], x) })
	speed("clear", func() { clear(x) })
	up, side := make([]uint16, 480*800), make([]uint16, 480*800)
	speed("turn", func() { display.Turn(side, up, 480, 800, 0, 0, 480, 800, false) })
	println("done")
}

// turnTest compares parts of a turned picture with the plain way to do it.
func turnTest() (bad int) {
	const w, h = 48, 80
	from, to := make([]uint16, w*h), make([]uint16, w*h)
	for i := range from {
		from[i] = uint16(i + 1)
	}
	for _, r := range [...][4]int{{0, 0, w, h}, {0, 0, 1, 1}, {9, 17, 23, 41}, {40, 72, 48, 80}, {31, 5, 33, 79}, {5, 5, 5, 5}} {
		for _, leftUp := range [...]bool{false, true} {
			clear(to)
			display.Turn(to, from, w, h, r[0], r[1], r[2], r[3], leftUp)
			x0, y0, x1, y1 := r[0]&^7, r[1]&^7, (r[2]+7)&^7, (r[3]+7)&^7
			for y := range h {
				for x := range w {
					at := x*h + h - 1 - y
					if leftUp {
						at = (w-1-x)*h + y
					}
					var want uint16
					if x >= x0 && x < x1 && y >= y0 && y < y1 {
						want = from[y*w+x]
					}
					if to[at] != want {
						bad++
					}
				}
			}
		}
	}
	return bad
}
