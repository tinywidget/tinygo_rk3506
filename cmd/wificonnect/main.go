// SPDX-License-Identifier: GPL-2.0-only

//go:build rk3506

// Command wificonnect connects to a Wi-Fi network, gets an address by DHCP and
// pings the router. Run tools/firmware.sh first, and write the network into
// network.txt in this folder, which git ignores:
//
//	name=My network
//	password=my password
//
// Both end up in the program file, so don't give that to others.
package main

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"tinygo_rk3506/aic8800"
	"tinygo_rk3506/aic8800/firmware"
	"tinygo_rk3506/usb"
)

//go:embed network.txt
var settings string

func main() {
	if err := run(); err != nil {
		fmt.Println("FAIL", err)
		return
	}
	fmt.Println("done")
}

func run() error {
	var name, password string
	for _, line := range strings.Split(settings, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if v, ok := strings.CutPrefix(line, "name="); ok {
			name = v
		} else if v, ok := strings.CutPrefix(line, "password="); ok {
			password = v
		}
	}
	if name == "" {
		return fmt.Errorf("network.txt has no name")
	}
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
	for round := 1; round <= 3; round++ {
		begin := time.Now()
		n, err := c.Connect(name, password)
		if err != nil {
			return err
		}
		fmt.Printf("round %d: connected in %d ms, channel %d, %d dBm, %v\n", round, time.Since(begin).Milliseconds(), n.Channel, n.Signal, n.Security)
		p := peer{c: c, mac: info.Address}
		begin = time.Now()
		if err := p.dhcp(uint32(round) + uint32(time.Now().UnixNano())); err != nil {
			return err
		}
		fmt.Printf("  address %v, router %v, in %d ms\n", p.ip, p.router, time.Since(begin).Milliseconds())
		if err := p.ping(20); err != nil {
			return err
		}
	}
	return c.Disconnect()
}
