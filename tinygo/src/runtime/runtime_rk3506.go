//go:build rk3506

package runtime

import (
	"runtime/volatile"
	"unsafe"
)

// The generic timer runs from the 24 MHz crystal: 125/3 ns a tick.
func ticksToNanoseconds(t timeUnit) int64  { return int64(t) * 125 / 3 }
func nanosecondsToTicks(ns int64) timeUnit { return timeUnit(ns * 3 / 125) }

// UART0, a 16550 with 32-bit registers. U-Boot has already set its pins and
// speed (1500000 baud).
const uart0 = uintptr(0xFF0A_0000)

func putchar(c byte) {
	pollInput()
	lsr := (*uint32)(unsafe.Pointer(uart0 + 0x14))
	for volatile.LoadUint32(lsr)&(1<<5) == 0 { // transmit buffer empty
	}
	volatile.StoreUint32((*uint32)(unsafe.Pointer(uart0)), uint32(c))
}

// Received bytes wait here for getchar.
var (
	input             [64]byte
	inputIn, inputOut uint8
)

// pollInput collects received bytes. Ctrl-C restarts the board, so that
// cmd/run can load the next program. It runs while the program sleeps or prints.
func pollInput() {
	for volatile.LoadUint32((*uint32)(unsafe.Pointer(uart0+0x14)))&1 != 0 {
		c := byte(volatile.LoadUint32((*uint32)(unsafe.Pointer(uart0))))
		if c == 3 {
			reset()
		}
		if inputIn-inputOut < uint8(len(input)) {
			input[inputIn%uint8(len(input))] = c
			inputIn++
		}
	}
}

func buffered() int {
	pollInput()
	return int(inputIn - inputOut)
}

func getchar() byte {
	for buffered() == 0 {
	}
	c := input[inputOut%uint8(len(input))]
	inputOut++
	return c
}

// reset restarts the board, through the firmware that U-Boot started.
//
//export rk3506_reset
func reset()

func exit(code int) { abort() }

func abort() {
	for {
		pollInput()
	}
}
