//go:build cortexa

// Runtime for ARMv7-A cores without an operating system. The board files
// (runtime_a7virt.go, runtime_rk3506.go) supply the serial port and the timer rate.
package runtime

import (
	"runtime/interrupt"
	"unsafe"
)

const zeroSizeAllocPtr uintptr = 16

//go:extern _sbss
var _sbss [0]byte

//go:extern _ebss
var _ebss [0]byte

// main is called by _start in targets/cortex-a7.s, with the stack set up and
// the MMU and data cache off.
//
//export main
func main() {
	for p := unsafe.Pointer(&_sbss); p != unsafe.Pointer(&_ebss); p = unsafe.Add(p, 4) {
		*(*uint32)(p) = 0
	}
	run()
	exit(0)
}

// cntpct reads the ARM generic timer's counter.
//
//export a7_cntpct
func cntpct() uint64

// sync/atomic.Value stores in two steps, and calls these so that nothing else
// runs in between. The program uses one core, so turning interrupts off will do.
var procPinned interrupt.State

//go:linkname procPin sync/atomic.runtime_procPin
func procPin() { procPinned = interrupt.Disable() }

//go:linkname procUnpin sync/atomic.runtime_procUnpin
func procUnpin() { interrupt.Restore(procPinned) }

func ticks() timeUnit { return timeUnit(cntpct()) }

func sleepTicks(d timeUnit) {
	end := ticks() + d
	pollInput() // even if the time is already over
	for ticks() < end {
		pollInput()
	}
}

// exception is called by the vectors in targets/cortex-a7.s and never
// returns. pc is the instruction at fault, addr and status are the CPU's
// data (DFAR, DFSR) or instruction (IFAR, IFSR) fault registers.
//
//export a7_exception
func exception(kind, pc, addr, status uintptr) {
	switch kind {
	case 1:
		print("\nCRASH: undefined instruction")
	case 3:
		print("\nCRASH: instruction fetch fault")
	case 4:
		print("\nCRASH: data access fault")
	default:
		print("\nCRASH: unexpected exception ", kind)
	}
	print(" at ")
	printptr(pc)
	print(", address ")
	printptr(addr)
	print(", status ")
	printptr(status)
	println()
	abort()
}
