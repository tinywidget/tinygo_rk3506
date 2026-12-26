// SPDX-License-Identifier: GPL-2.0-only

//go:build rk3506

package aic8800

import (
	"encoding/binary"
	"runtime/volatile"
	"time"
	"unsafe"
)

func init() { random = hardwareRandom }

// hardwareRandom reads the RK3506's random number generator.
func hardwareRandom(b []byte) error {
	const (
		control, state, data = 0x10, 0x14, 0x70
		request              = 1 << 3
		all                  = 0xFFFF << 16 // which bits to change
	)
	reg := func(offset uintptr) *uint32 { return (*uint32)(unsafe.Pointer(0xFF71_0000 + offset)) }
	defer volatile.StoreUint32(reg(control), all)
	var last [32]byte
	for len(b) > 0 {
		volatile.StoreUint32(reg(state), volatile.LoadUint32(reg(state)))
		volatile.StoreUint32(reg(control), all|request)
		for start := time.Now(); volatile.LoadUint32(reg(state))&request == 0; {
			if time.Since(start) > 10*time.Millisecond {
				return errRandom
			}
		}
		var now [32]byte
		for i := uintptr(0); i < 32; i += 4 {
			binary.LittleEndian.PutUint32(now[i:], volatile.LoadUint32(reg(data+i)))
		}
		if now == last { // also when it's all zeros
			return errRandom
		}
		last = now
		b = b[copy(b, now[:]):]
	}
	return nil
}
