package display

// What RGA2, the chip's 2D engine, needs to know to turn a picture. This file
// only works the numbers out, so that go test can check them on a PC.

// Indexes in an RGA2 command: it is a copy of registers 0x100 to 0x17C.
const (
	rgaMode    = (0x100 - 0x100) / 4
	rgaSrcInfo = (0x104 - 0x100) / 4 // bits 0-3 format, 10-11 quarter turns clockwise
	rgaSrcBase = (0x108 - 0x100) / 4
	rgaSrcVir  = (0x118 - 0x100) / 4 // line length in 32-bit words
	rgaSrcAct  = (0x11C - 0x100) / 4 // height-1, width-1
	rgaDstInfo = (0x138 - 0x100) / 4
	rgaDstBase = (0x13C - 0x100) / 4 // where the first pixel of the source goes
	rgaDstVir  = (0x148 - 0x100) / 4
	rgaDstAct  = (0x14C - 0x100) / 4

	rgaRGB565      = 4
	rgaGradientSat = 1 << 6 // Linux always sets it
)

// rgaTurn fills in the command for the same job as Turn. The part has to be
// within the picture already. first and last+1 are the lines of the target
// that it writes in.
func rgaTurn(c *[32]uint32, to, from uint32, w, h, x0, y0, x1, y1 int, leftUp bool) (first, end int) {
	turns, row, col := uint32(1), x0, h-1-y0
	first, end = x0, x1
	if leftUp {
		turns, row, col = 3, w-1-x0, y0
		first, end = w-x1, w-x0
	}
	*c = [32]uint32{}
	c[rgaMode] = rgaGradientSat
	c[rgaSrcInfo] = turns<<10 | rgaRGB565
	c[rgaSrcBase] = from + uint32(y0*w+x0)*2
	c[rgaSrcVir] = uint32(w / 2)
	c[rgaSrcAct] = uint32(y1-y0-1)<<16 | uint32(x1-x0-1)
	c[rgaDstInfo] = rgaRGB565
	c[rgaDstBase] = to + uint32(row*h+col)*2
	c[rgaDstVir] = uint32(h / 2)
	c[rgaDstAct] = uint32(x1-x0-1)<<16 | uint32(y1-y0-1)
	return first, end
}
