// SPDX-License-Identifier: GPL-2.0-only

//go:build rk3506

// Command wificonnect joins a Wi-Fi network and fetches pages from the
// internet with net/http. Run tools/firmware.sh first, and write the network
// into network.txt in this folder, which git ignores:
//
//	name=My network
//	password=my password
//
// Both end up in the program file, so don't give that to others.
package main

import (
	_ "embed"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"tinygo_rk3506/aic8800"
	"tinygo_rk3506/aic8800/firmware"
	"tinygo_rk3506/usb"
	"tinygo_rk3506/wifinet"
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
	l, err := wifinet.New(c, info.Address, "lyra")
	if err != nil {
		return err
	}
	for round := 1; round <= 3; round++ {
		begin := time.Now()
		if err := l.Join(name, password); err != nil {
			return err
		}
		s := l.Status()
		fmt.Printf("round %d: joined in %d ms, address %v, %d dBm\n", round, time.Since(begin).Milliseconds(), s.Address, s.Network.Signal)
		begin = time.Now()
		a, err := net.ResolveTCPAddr("tcp", "example.com:80")
		if err != nil {
			return err
		}
		fmt.Printf("  example.com:80 is %v, in %d ms\n", a, time.Since(begin).Milliseconds())
		for _, url := range []string{
			"http://example.com/",
			"http://api.open-meteo.com/v1/forecast?latitude=0&longitude=0&current=temperature_2m",
			"http://speed.cloudflare.com/__down?bytes=3000000",
		} {
			if err := fetch(url); err != nil {
				return fmt.Errorf("%s: %w", url, err)
			}
		}
	}
	return l.Leave()
}

func fetch(url string) error {
	begin := time.Now()
	r, err := http.Get(url)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	first := time.Since(begin)
	n, err := io.Copy(io.Discard, r.Body)
	if err != nil {
		return fmt.Errorf("after %d bytes: %w", n, err)
	}
	all := time.Since(begin)
	fmt.Printf("  %s: %s, %d bytes, headers after %d ms, all after %d ms\n", url, r.Status, n, first.Milliseconds(), all.Milliseconds())
	if r.StatusCode != 200 {
		return fmt.Errorf("status %s", r.Status)
	}
	return nil
}
