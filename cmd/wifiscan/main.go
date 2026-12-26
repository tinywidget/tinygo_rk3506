// SPDX-License-Identifier: GPL-2.0-only

//go:build rk3506

// Command wifiscan lists the Wi-Fi networks, heard with each of the board's
// two antennas. Run tools/firmware.sh first.
package main

import (
	"fmt"
	"runtime/volatile"
	"time"
	"unsafe"

	"tinygo_rk3506/aic8800"
	"tinygo_rk3506/aic8800/firmware"
	"tinygo_rk3506/usb"
)

func main() {
	if err := run(); err != nil {
		fmt.Println("FAIL", err)
		return
	}
	fmt.Println("done")
}

func run() error {
	aic8800.UseAntenna(aic8800.Onboard)
	h, err := usb.Open()
	if err != nil {
		return err
	}
	devices, err := h.Devices()
	if err != nil {
		return err
	}
	c, err := aic8800.Open(devices)
	if err != nil {
		return err
	}
	info, err := c.Start(aic8800.Firmware{Patch: firmware.Patch, PatchTable: firmware.PatchTable, Calibration: firmware.Calibration})
	if err != nil {
		return err
	}
	fmt.Printf("started, address %x\n", info.Address)
	for round := 0; round < 4; round++ {
		antenna, name := aic8800.Onboard, "onboard antenna"
		if round%2 == 1 {
			antenna, name = aic8800.Connector, "antenna connector"
		}
		aic8800.UseAntenna(antenna)
		level := volatile.LoadUint32((*uint32)(unsafe.Pointer(uintptr(0xFF87_0070)))) >> 23 & 1
		begin := time.Now()
		networks, err := c.Scan()
		if err != nil {
			return err
		}
		fmt.Printf("%s (pin reads %d): %d networks in %d ms\n", name, level, len(networks), time.Since(begin).Milliseconds())
		for _, n := range networks {
			fmt.Printf("%5d dBm  channel %2d  %x  %-10v  %q\n", n.Signal, n.Channel, n.BSSID, n.Security, n.Name)
		}
	}
	return nil
}
