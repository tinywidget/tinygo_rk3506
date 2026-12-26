//go:build cortexa

package display

import "unsafe"

//export a7_turn
func turnSquares(dst, src unsafe.Pointer, dstStep, srcStep, n int)

// Turn copies a part of an upright picture into one that lies on its side, for
// a display that is mounted a quarter turned. The upright one, from, is w x h
// pixels, both multiples of 8; to is h x w. The part is x0 <= x < x1 and
// y0 <= y < y1, and grows to multiples of 8. leftUp says which side of the
// display is up: its left or its right.
func Turn(to, from []uint16, w, h, x0, y0, x1, y1 int, leftUp bool) {
	if w%8 != 0 || h%8 != 0 || len(to) < w*h || len(from) < w*h {
		panic("display: Turn needs pictures of one size, in multiples of 8")
	}
	x0, y0 = max(x0, 0)&^7, max(y0, 0)&^7
	x1, y1 = min((x1+7)&^7, w), min((y1+7)&^7, h)
	// Tiles of 32x32, so that the lines they touch stay in the cache.
	for ty := y0; ty < y1; ty = (ty + 32) &^ 31 {
		yEnd := min((ty+32)&^31, y1)
		for tx := x0; tx < x1; tx = (tx + 32) &^ 31 {
			n := (min((tx+32)&^31, x1) - tx) / 8
			for y := ty; y < yEnd; y += 8 {
				if leftUp {
					turnSquares(unsafe.Pointer(&to[(w-1-tx)*h+y]), unsafe.Pointer(&from[y*w+tx]), -2*h, 2*w, n)
				} else {
					turnSquares(unsafe.Pointer(&to[tx*h+h-8-y]), unsafe.Pointer(&from[(y+7)*w+tx]), 2*h, -2*w, n)
				}
			}
		}
	}
}
