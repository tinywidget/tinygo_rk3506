//go:build rk3506

// Command camtest receives pictures from a USB camera and counts them. It
// shows and keeps none.
package main

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"time"

	"tinygo_rk3506/camera"
	"tinygo_rk3506/usb"
)

func main() {
	if err := run(); err != nil {
		fmt.Println("FAIL", err)
	}
	fmt.Println("done")
}

func run() error {
	h, err := usb.Open()
	if err != nil {
		return err
	}
	c, err := camera.Find(h)
	if err != nil {
		return err
	}
	fmt.Printf("%q %v\n", c.Name, c.Sizes)
	for _, keep := range []bool{false, true} {
		if err := c.KeepRate(keep); err != nil {
			fmt.Println(err)
		}
		for _, s := range c.Sizes {
			if s.W != 640 && s.W != 1280 && s.W != 1920 {
				continue
			}
			if err := c.Start(s); err != nil {
				return err
			}
			c.Stats = camera.Stats{}
			var last []byte
			for start := time.Now(); time.Since(start) < 3*time.Second; {
				if last, err = c.Next(2 * time.Second); err != nil {
					return err
				}
			}
			stats := c.Stats
			if err := c.Stop(); err != nil {
				return err
			}
			start := time.Now()
			_, err := jpeg.Decode(bytes.NewReader(last))
			fmt.Printf("%dx%d, keep the rate %v: %+v in 3 s; the last has %d bytes, decoded in %d ms, %v\n",
				s.W, s.H, keep, stats, len(last), time.Since(start).Milliseconds(), err)
		}
	}
	return nil
}
