//go:build rk3506

// Command wifitest reads the Wi-Fi chip's ID many times, and starts the USB
// bus over in between, which the chip doesn't always take well.
package main

import (
	"fmt"
	"time"

	"tinygo_rk3506/aic8800"
	"tinygo_rk3506/usb"
)

const rounds, reads = 10, 500

func main() {
	h, err := usb.Open()
	if err != nil {
		fmt.Println("FAIL", err)
		return
	}
	for round := 1; round <= rounds; round++ {
		if err := test(h); err != nil {
			fmt.Println("FAIL in round", round, err)
			return
		}
	}
	fmt.Println("done")
}

func test(h *usb.Host) error {
	start := time.Now()
	devices, err := h.Devices()
	if err != nil {
		return err
	}
	for _, d := range devices {
		if d.Err != nil {
			fmt.Println("port", d.Port, d.Err)
		}
	}
	c, err := aic8800.Open(devices)
	if err != nil {
		return err
	}
	chip, rom, err := c.ID()
	if err != nil {
		return err
	}
	fmt.Printf("chip ID %02x, ROM %02x, after %d ms;", chip, rom, time.Since(start).Milliseconds())
	start = time.Now()
	for i := range reads {
		a, b, err := c.ID()
		if err != nil {
			return fmt.Errorf("read %d: %w", i, err)
		}
		if a != chip || b != rom {
			return fmt.Errorf("read %d: chip ID %02x, ROM %02x", i, a, b)
		}
	}
	fmt.Printf(" %d more reads, %d us each\n", reads*2, time.Since(start).Microseconds()/(reads*2))
	return nil
}
