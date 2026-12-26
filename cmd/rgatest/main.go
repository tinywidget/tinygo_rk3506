//go:build rk3506

// Command rgatest turns pictures with the 2D engine, compares every pixel with
// the plain way to do it, and measures it against display.Turn. Board only. It
// doesn't need the display.
package main

import (
	"time"
	"unsafe"

	"tinygo_rk3506/display"
)

const w, h = 480, 800

// picture starts on a cache line.
func picture() []uint16 {
	b := make([]uint16, w*h+64)
	skip := (64 - uintptr(unsafe.Pointer(&b[0]))%64) % 64 / 2
	return b[skip : int(skip)+w*h]
}

func reg(a uintptr) uint32 { return *(*uint32)(unsafe.Pointer(a)) }

func main() {
	t, err := display.OpenTurner()
	if err != nil {
		println(err.Error())
		return
	}
	println("version", t.Version(), "clock setting", reg(0xFF9A_03EC), "gates", reg(0xFF9A_0854))
	from, to := picture(), picture()
	for i := range from {
		from[i] = uint16(i%65521) + 1
	}
	bad := 0
	for _, r := range [...][4]int{{0, 0, w, h}, {0, 0, 8, 8}, {9, 17, 23, 41}, {472, 792, 480, 800}, {200, 0, 280, 800}} {
		for _, leftUp := range [...]bool{false, true} {
			for i := range to { // stays in the cache, to see that Start deals with it
				to[i] = 0xAAAA
			}
			if err = t.Start(to, from, w, h, r[0], r[1], r[2], r[3], leftUp); err == nil {
				err = t.Wait()
			}
			if err != nil {
				println(err.Error())
				return
			}
			wrong := 0
			x0, y0, x1, y1 := r[0]&^7, r[1]&^7, (r[2]+7)&^7, (r[3]+7)&^7
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					at := x*h + h - 1 - y
					if leftUp {
						at = (w-1-x)*h + y
					}
					want := uint16(0xAAAA)
					if x >= x0 && x < x1 && y >= y0 && y < y1 {
						want = from[y*w+x]
					}
					if to[at] != want {
						if wrong == 0 {
							println("WRONG part", r[0], r[1], r[2], r[3], "leftUp", leftUp, "pixel", x, y, "is", to[at], "want", want)
						}
						wrong++
					}
				}
			}
			bad += wrong
		}
	}
	println("wrong pixels:", bad)

	const rounds = 20
	var starting, all, cpu time.Duration
	for i := 0; i < rounds; i++ {
		for j := range from { // the source is in the cache, as after drawing
			from[j]++
		}
		a := time.Now()
		if err = t.Start(to, from, w, h, 0, 0, w, h, false); err != nil {
			println(err.Error())
			return
		}
		starting += time.Since(a)
		if err = t.Wait(); err != nil {
			println(err.Error())
			return
		}
		all += time.Since(a)
		for j := range from {
			from[j]++
		}
		a = time.Now()
		display.Turn(to, from, w, h, 0, 0, w, h, false)
		cpu += time.Since(a)
	}
	println("whole picture, us: engine", int(all.Microseconds()/rounds), "of which the CPU is busy starting", int(starting.Microseconds()/rounds), "- display.Turn", int(cpu.Microseconds()/rounds))
	println("done")
}
