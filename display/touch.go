//go:build rk3506

package display

import "time"

// The touch chip, a FocalTech FT5x06 or one that works like it, is on the same
// I2C bus as the panel's control chip. The one of a Waveshare display is
// particular: the count has to be read alone, and the position in one go. Other
// ways give 255 or 0 for some of the bytes.
const (
	touchAddr  = 0x38
	touchCount = 0x02 // how many fingers
	touchFirst = 0x03 // 4 bytes for the first finger: x and y, high byte first

	touchGap    = 2 * time.Millisecond  // rest between two questions
	touchLate   = 30 * time.Millisecond // no answer by then is an error
	conRegister = 1 << 1                // send the address and the register, then receive
)

// touch is what the chip said last, and the question that is on its way.
var touch struct {
	busy    bool
	asked   uint32    // the register
	since   time.Time // when the question or the rest began
	next    uint32    // the register to ask for next
	x, y    int
	down    bool
	err     error // not told yet
	answers int
}

// Touch returns where the first finger is, in pixels of the screen. Answers
// take the bus some milliseconds. Touch doesn't wait for them, and returns what
// it knows. They come in while Wait waits, and when Touch is called.
func (d *Display) Touch() (x, y int, down bool, err error) {
	d.pollTouch()
	err, touch.err = touch.err, nil
	return touch.x, touch.y, touch.down, err
}

// TouchAnswers counts the times that the chip has told all it knows.
func (d *Display) TouchAnswers() int { return touch.answers }

// pollTouch takes an answer if there is one, or asks the next question.
func (d *Display) pollTouch() {
	t := &touch
	past := time.Since(t.since)
	if !t.busy {
		if past < touchGap {
			return
		}
		n := uint32(4)
		if t.next != touchFirst {
			t.next, n = touchCount, 1
		}
		store(i2cMRXAddr, touchAddr<<1|1<<24)
		store(i2cMRXReg, t.next|1<<24)
		t.since = time.Now()
		if err := i2cStart(conRegister | conLastNAK); err != nil {
			i2cStop()
			t.err, t.next = err, touchCount
			return
		}
		store(i2cMRXCnt, n)
		t.busy, t.asked = true, t.next
		return
	}
	got := load(i2cIPD)
	if got&(ipdReceived|ipdNAK) == 0 && past < touchLate {
		return
	}
	a := load(i2cRX)
	err := i2cStop()
	t.busy, t.since, t.next = false, time.Now(), touchCount
	if got&ipdReceived == 0 || got&ipdNAK != 0 {
		err = errI2C
	}
	if err != nil {
		t.err = err
		return
	}
	if t.asked == touchCount {
		if n := a & 0xFF; n > 0 && n <= 10 { // it may say 255 while it starts
			t.next = touchFirst
			return
		}
		t.down = false
		t.answers++
		return
	}
	t.answers++
	x, y := int(a&0xF)<<8|int(a>>8&0xFF), int(a>>16&0xF)<<8|int(a>>24)
	if x < d.W && y < d.H {
		// The chip counts from the corner opposite the picture's first pixel.
		t.x, t.y, t.down = d.W-1-x, d.H-1-y, true
	}
}

// finishTouch frees the bus for something else.
func finishTouch() {
	if touch.busy {
		i2cWait(ipdReceived)
		i2cStop()
		touch.busy, touch.since = false, time.Now()
	}
}
