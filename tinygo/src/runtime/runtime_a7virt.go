//go:build a7virt

package runtime

import (
	"runtime/volatile"
	"unsafe"
)

// QEMU's timer runs at 62.5 MHz: 16 ns a tick.
func ticksToNanoseconds(t timeUnit) int64  { return int64(t) * 16 }
func nanosecondsToTicks(ns int64) timeUnit { return timeUnit(ns / 16) }

func putchar(c byte) {
	volatile.StoreUint32((*uint32)(unsafe.Pointer(uintptr(0x0900_0000))), uint32(c)) // PL011 data
}

// poweroff asks QEMU to quit.
//
//export a7virt_off
func poweroff()

func exit(code int) { abort() }

func abort() {
	poweroff()
	for {
	}
}

func pollInput()    {}
func getchar() byte { return 0 }
func buffered() int { return 0 }
