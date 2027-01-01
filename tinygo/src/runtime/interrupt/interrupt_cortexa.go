//go:build cortexa

package interrupt

type State uintptr

//export a7_irqoff
func irqoff() uintptr

//export a7_irqrestore
func irqrestore(uintptr)

func Disable() State  { return State(irqoff()) }
func Restore(s State) { irqrestore(uintptr(s)) }

//export a7_cpsr
func cpsr() uintptr

// In returns whether the CPU handles an interrupt right now.
func In() bool { return cpsr()&0x1F == 0x12 }
