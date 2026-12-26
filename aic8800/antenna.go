// SPDX-License-Identifier: GPL-2.0-only

//go:build rk3506

package aic8800

import (
	"runtime/volatile"
	"unsafe"
)

// Antenna is one of the Lyra Zero W's.
type Antenna uint32

const (
	Connector Antenna = 0 // the IPEX connector
	Onboard   Antenna = 1
)

// UseAntenna switches the radio to an antenna. After power-on nothing drives
// the switch, so call this before using the radio.
func UseAntenna(a Antenna) {
	// GPIO1_C7. The upper half of these registers says which bits to change.
	const gpio1, bit = uintptr(0xFF87_0000), 7
	reg := func(offset uintptr) *uint32 { return (*uint32)(unsafe.Pointer(gpio1 + offset)) }
	volatile.StoreUint32(reg(0x4), 1<<(bit+16)|uint32(a)<<bit) // level
	volatile.StoreUint32(reg(0xC), 1<<(bit+16)|1<<bit)         // output
}
