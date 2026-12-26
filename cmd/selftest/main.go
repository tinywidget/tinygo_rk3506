package main

import (
	"math"
	"runtime"
	"time"
)

//go:noinline
func mix(a, b, c, d, e float64) float64 {
	x, y, z := a*b, c*d, a*e
	for i := 0; i < 50; i++ {
		x += a
		y += b
		z += c
		time.Sleep(20 * time.Microsecond)
	}
	return x + y + z + a + b + c + d + e
}

func main() {
	println("hello from TinyGo on a bare Cortex-A7")
	c := make(chan float64)
	for i := 1; i <= 4; i++ {
		go func() { f := float64(i); c <- mix(f, f+1, f+2, f+3, f+4) }()
	}
	var sum float64
	for i := 0; i < 4; i++ {
		sum += <-c
	}
	println("float sum with task switches (want 2404):", sum)
	for i := 0; i < 20000; i++ {
		b := make([]byte, 4096)
		b[1] = byte(i)
	}
	runtime.GC()
	t := time.Now()
	time.Sleep(100 * time.Millisecond)
	println("slept ms:", time.Since(t).Milliseconds())

	// Write and check 32 MB in pieces, to see that memory holds and how fast
	// it is.
	const words = 1 << 20
	buf := make([]uint32, words)
	bad := 0
	t = time.Now()
	for round := uint32(0); round < 8; round++ {
		for i := range buf {
			buf[i] = uint32(i)*2654435761 + round
		}
		for i := range buf {
			if buf[i] != uint32(i)*2654435761+round {
				bad++
			}
		}
	}
	println("memory errors:", bad, "in ms:", time.Since(t).Milliseconds())
	println("wrong maths functions:", wrongMaths())
	println("done")
}

// wrongMaths compares functions of the C library, which the linker takes for
// some of Go's, with known results. They go wrong together if it was built for
// passing floats in other registers than Go does.
func wrongMaths() (wrong int) {
	x := 1.75
	for _, t := range [...][2]float64{
		{math.Exp(x), 5.754602676005731}, {math.Log(x), 0.5596157879354227}, {math.Pow(x, 1.5), 2.315032397181517},
		{math.Sin(x), 0.9839859468739369}, {math.Cos(x), -0.17824605564949209}, {math.Floor(x), 1}, {math.Ceil(x), 2},
		{math.Sqrt(x), 1.3228756555322954}, {math.Mod(x, 0.4), 0.15}, {float64(float32(x)), 1.75},
	} {
		if math.Abs(t[0]-t[1]) > 1e-12 {
			wrong++
		}
	}
	return wrong
}
