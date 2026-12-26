//go:build rk3506

// Command usbtest lists what is connected to the board's USB host, the Wi-Fi
// chip among it.
package main

import (
	"fmt"
	"time"

	"tinygo_rk3506/usb"
)

func main() {
	h, err := usb.Open()
	if err != nil {
		fmt.Println("FAIL", err)
		return
	}
	for round := 1; round <= 3; round++ { // starting over has to work too
		start := time.Now()
		list, err := h.Devices()
		if err != nil {
			fmt.Println("FAIL", err)
			return
		}
		fmt.Printf("round %d: %d devices, %d ms\n", round, len(list), time.Since(start).Milliseconds())
		for _, d := range list {
			show(d)
		}
	}
	fmt.Println("done")
}

func show(d *usb.Device) {
	fmt.Printf("port %-6s address %d  %04x:%04x  %s  class %02x  %q %q\n",
		d.Port, d.Address, d.Vendor, d.Product, d.Speed, d.Class, d.Manufacturer, d.Name)
	if d.Err != nil {
		fmt.Println("    FAIL", d.Err)
	}
	for _, i := range d.Interfaces {
		fmt.Printf("    interface %d.%d  class %02x/%02x/%02x ", i.Number, i.Alternate, i.Class, i.SubClass, i.Protocol)
		for _, e := range i.Endpoints {
			fmt.Printf(" %02x:%s:%d", e.Address, [...]string{"control", "iso", "bulk", "int"}[e.Type], e.MaxPacket)
		}
		fmt.Println()
	}
}
