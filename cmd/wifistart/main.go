// SPDX-License-Identifier: GPL-2.0-only

//go:build rk3506

// Command wifistart loads the Wi-Fi chip's firmware and calibrates its radio,
// several times. Run tools/firmware.sh first.
package main

import (
	"errors"
	"fmt"
	"time"

	"tinygo_rk3506/aic8800"
	"tinygo_rk3506/aic8800/firmware"
	"tinygo_rk3506/usb"
)

func main() {
	h, err := usb.Open()
	if err != nil {
		fmt.Println("FAIL", err)
		return
	}
	for round := 1; round <= 3; round++ {
		if err := start(h, round); err != nil {
			fmt.Println("FAIL in round", round, err)
			return
		}
	}
	fmt.Println("done")
}

func start(h *usb.Host, round int) error {
	devices, err := h.Devices()
	if err != nil {
		return err
	}
	c, err := aic8800.Open(devices)
	if err != nil {
		return err
	}
	begin := time.Now()
	if round == 1 {
		c.Trace = func(step string) { fmt.Printf("%5d ms  %s\n", time.Since(begin).Milliseconds(), step) }
	}
	info, err := c.Start(aic8800.Firmware{Patch: firmware.Patch, PatchTable: firmware.PatchTable, Calibration: firmware.Calibration})
	fmt.Printf("round %d: %d ms, address %x, firmware %q, version %08x, features %08x\n",
		round, time.Since(begin).Milliseconds(), info.Address, info.Firmware, info.Version, info.Features)
	if err == nil && (info.Address == [6]byte{} || info.Address[0]&1 != 0) {
		err = errors.New("not a usable MAC address")
	}
	return err
}
