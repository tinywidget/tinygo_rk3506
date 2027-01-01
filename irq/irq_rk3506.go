//go:build rk3506

// Package irq calls functions when a device asks for attention, whatever the
// program is doing.
package irq

import (
	"runtime/volatile"
	"unsafe"
)

// The interrupt controller is an ARM GIC-400.
const (
	distributor = uintptr(0xFF58_1000)
	gicdCtlr    = distributor + 0x000
	gicdEnable  = distributor + 0x100 // a bit for each number
	gicdDisable = distributor + 0x180
	gicdForget  = distributor + 0x280
	gicdPrio    = distributor + 0x400 // a byte for each number
	gicdTarget  = distributor + 0x800

	cpu      = uintptr(0xFF58_2000)
	giccCtlr = cpu + 0x00
	giccPmr  = cpu + 0x04
	giccIar  = cpu + 0x0C
	giccEoir = cpu + 0x10

	numbers = 256
)

func load(r uintptr) uint32     { return volatile.LoadUint32((*uint32)(unsafe.Pointer(r))) }
func store(r uintptr, v uint32) { volatile.StoreUint32((*uint32)(unsafe.Pointer(r)), v) }
func storeByte(r uintptr, v uint8) {
	volatile.StoreUint8((*uint8)(unsafe.Pointer(r)), v)
}

//export a7_irqon
func irqon()

var (
	handlers [numbers]func()
	started  bool
)

// Handle has f called for an interrupt from now on. The number is the one of
// the controller: 32 more than the "GIC_SPI" number in Linux's device trees.
//
// f interrupts the program anywhere. It has to be short, must make its device
// stop asking, and must not allocate memory, print, wait or use a mutex or
// channel. What it shares with the rest needs runtime/volatile.
func Handle(number int, f func()) {
	bit, word := uint32(1)<<(number%32), uintptr(number/32*4)
	if !started {
		started = true
		for i := uintptr(0); i < numbers/8; i += 4 { // whatever U-Boot used
			store(gicdDisable+i, 0xFFFF_FFFF)
			store(gicdForget+i, 0xFFFF_FFFF)
		}
		store(gicdCtlr, 1)
		store(giccPmr, 0xFF) // every priority
		store(giccCtlr, 1)
	}
	store(gicdDisable+word, bit)
	handlers[number] = f
	storeByte(gicdPrio+uintptr(number), 0x80)
	storeByte(gicdTarget+uintptr(number), uint8(load(gicdTarget))) // this core
	store(gicdEnable+word, bit)
	irqon()
}

// interrupted is called by the vectors in tinygo/targets/cortex-a7.s.
//
//export a7_irq
func interrupted() {
	number := load(giccIar)
	if n := number & 0x3FF; n < numbers && handlers[n] != nil {
		handlers[n]()
		store(giccEoir, number)
	} else if n < 1020 {
		store(giccEoir, number)
	}
}
