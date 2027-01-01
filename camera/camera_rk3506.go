//go:build rk3506

package camera

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"tinygo_rk3506/usb"
)

// Camera is a connected camera.
type Camera struct {
	assembler
	Name  string
	Sizes []Size

	dev    *usb.Device
	f      functions
	stream *usb.Stream
}

// Find resets the bus and returns the first camera there. If others use the bus
// too, get the devices with usb.Host.Watch, and use Open.
func Find(h *usb.Host) (*Camera, error) {
	list, err := h.Devices()
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if c, err := Open(d); err != ErrNoCamera {
			return c, err
		}
	}
	return nil, ErrNoCamera
}

var ErrNoCamera = errors.New("camera: none found")

// Open gets a device ready if it is a camera. Otherwise it returns ErrNoCamera.
func Open(d *usb.Device) (*Camera, error) {
	f, ok := parse(d.Config)
	if !ok || d.Err != nil {
		return nil, ErrNoCamera
	}
	return &Camera{assembler: newAssembler(), Name: d.Name, Sizes: f.sizes, dev: d, f: f}, d.Configure()
}

// KeepRate says whether pictures come at the full rate also when there is
// little light, and are darker then. Call it before Start.
func (c *Camera) KeepRate(on bool) error {
	if !c.f.exposure {
		return errors.New("camera: it has no such setting")
	}
	slower := []byte{1}
	if on {
		slower[0] = 0
	}
	return c.dev.ControlOut(0x21, 1, 3<<8, uint16(c.f.terminal)<<8|uint16(c.f.control), slower)
}

// Start starts the pictures. From then on, Poll or Next has to be called at
// least every 60 ms.
func (c *Camera) Start(s Size) error {
	if err := c.Stop(); err != nil {
		return err
	}
	n := uint16(c.f.stream)
	// Say what we want, hear what we get, and agree.
	b := make([]byte, 26)
	b[0], b[2], b[3] = 1, s.format, s.frame
	binary.LittleEndian.PutUint32(b[4:], uint32(s.Interval))
	if err := c.dev.ControlOut(0x21, 1, 1<<8, n, b); err != nil {
		return fmt.Errorf("camera: asking for the size: %w", err)
	}
	if _, err := c.dev.ControlIn(0xA1, 0x81, 1<<8, n, b); err != nil {
		return fmt.Errorf("camera: its answer: %w", err)
	}
	if err := c.dev.ControlOut(0x21, 1, 2<<8, n, b); err != nil {
		return fmt.Errorf("camera: setting the size: %w", err)
	}
	// The smallest of its ways to send that has room for what it wants to.
	need := int(binary.LittleEndian.Uint32(b[22:]))
	var use *usb.Interface
	room := func(i *usb.Interface) int { return i.Endpoints[0].MaxPacket * (i.Endpoints[0].Extra + 1) }
	for i := range c.dev.Interfaces {
		f := &c.dev.Interfaces[i]
		if f.Number != c.f.stream || len(f.Endpoints) == 0 || f.Endpoints[0].Type != usb.Isochronous {
			continue
		}
		if use == nil || room(use) < need && room(f) > room(use) || room(f) >= need && room(f) < room(use) {
			use = f
		}
	}
	if use == nil {
		return errors.New("camera: it sends in a way that isn't supported")
	}
	if err := c.dev.SetInterface(use.Number, use.Alternate); err != nil {
		return fmt.Errorf("camera: starting: %w", err)
	}
	c.begun, c.isReady, c.building = false, false, c.building[:0]
	var err error
	c.stream, err = c.dev.OpenStream(use.Endpoints[0])
	return err
}

// Poll takes what has arrived. Next does it too; call it during long work.
func (c *Camera) Poll() {
	if c.stream != nil {
		c.stream.Read(c.add)
		c.Late = c.stream.Lost()
	}
}

// Next waits for a picture and returns it, a JPEG file. The next call may
// overwrite it. If pictures come faster than that, it is the newest.
func (c *Camera) Next(timeout time.Duration) ([]byte, error) {
	if c.stream == nil {
		return nil, errors.New("camera: it isn't started")
	}
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		c.Poll()
		if p := c.take(); p != nil {
			return p, nil
		}
		if c.dev.Gone() {
			return nil, usb.ErrGone
		}
		if time.Since(start) > timeout {
			return nil, errors.New("camera: no picture in time")
		}
	}
}

// Stop ends the pictures.
func (c *Camera) Stop() error {
	if c.stream != nil {
		err := c.stream.Close()
		c.stream = nil
		if err != nil {
			return err
		}
	}
	if c.dev.Gone() {
		return nil
	}
	return c.dev.SetInterface(c.f.stream, 0)
}
