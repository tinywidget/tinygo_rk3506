//go:build cortexa

package interrupt

type State uintptr

//export a7_irqoff
func irqoff() uintptr

//export a7_irqrestore
func irqrestore(uintptr)

func Disable() State  { return State(irqoff()) }
func Restore(s State) { irqrestore(uintptr(s)) }
func In() bool        { return false }
