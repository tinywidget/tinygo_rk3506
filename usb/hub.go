package usb

import (
	"slices"
	"time"
)

// Features and status bits of a hub's port.
const (
	portEnable      = 1
	portReset       = 4
	portPower       = 8
	portConnected   = 16 // the "has changed" ones, to clear
	portResetDone   = 20
	statusConnected = 1 << 0
	statusEnabled   = 1 << 1
	statusLow       = 1 << 9
	statusHigh      = 1 << 10
	changedConnect  = 1 << 16
	changedReset    = 1 << 20
)

// port is what the host knows about a hub's port.
type port struct {
	dev   *Device
	after time.Time // don't try again before
	tries int
}

// addHub turns a hub's ports on and adds what is connected to them.
func (h *Host) addHub(hub *Device) error {
	if err := hub.Configure(); err != nil {
		return err
	}
	var b [9]byte
	n, err := hub.ControlIn(0x20, 6, 0x29<<8, 0, b[:])
	if err != nil {
		return err
	}
	if n < 7 {
		return errShort
	}
	hub.ports = make([]port, b[2])
	for i := range hub.ports {
		if err := hub.request(0x23, 3, portPower, uint16(i+1)); err != nil {
			return err
		}
	}
	// The hub says how long its power takes, in steps of 2 ms. Devices may
	// take 100 ms more to show up, and then need 100 ms of rest.
	time.Sleep(time.Duration(b[5])*2*time.Millisecond + 200*time.Millisecond)
	for i := range hub.ports {
		h.addAt(hub, i)
	}
	return nil
}

// addAt adds what is connected to a hub's port.
func (h *Host) addAt(hub *Device, i int) {
	p := &hub.ports[i]
	d, err := h.add(hub, i+1, func() (Speed, bool, error) { return hub.resetHubPort(uint16(i + 1)) })
	if err != nil {
		// Something is there but doesn't start.
		d = h.device(hub, i+1, Full)
		d.Err = err
		h.list = append(h.list, d)
	}
	p.dev = d
	if d == nil || d.Err == nil {
		p.tries = 0
		return
	}
	// Or it goes on answering in place of the next one to start.
	hub.request(0x23, 1, portEnable, uint16(i+1))
	p.tries = min(p.tries+1, 5)
	p.after = time.Now().Add(time.Second / 4 << p.tries)
}

// remove takes a device and what is behind it out of the list.
func (h *Host) remove(d *Device) {
	d.gone = true
	for i := range d.ports {
		if c := d.ports[i].dev; c != nil {
			h.remove(c)
		}
	}
	h.list = slices.DeleteFunc(h.list, func(o *Device) bool { return o == d })
}

// Update looks for devices that were connected or disconnected since Devices
// or the last Update, and returns the new ones. The others go on working
// meanwhile. The ones that are gone say so in Gone. One that couldn't be started
// is tried again now and then, and returned each time.
func (h *Host) Update() ([]*Device, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	before := slices.Clone(h.list)
	for _, hub := range before {
		for i := range hub.ports {
			if hub.gone {
				break
			}
			p := &hub.ports[i]
			s, err := hub.portStatus(uint16(i + 1))
			if err != nil {
				if hub.Port == "1" {
					return nil, err
				}
				break // it was likely unplugged, which its own hub will say
			}
			connected := s&statusConnected != 0
			if s&changedConnect != 0 {
				hub.request(0x23, 1, portConnected, uint16(i+1))
				p.tries, p.after = 0, time.Time{}
			}
			if d := p.dev; d != nil && (!connected || s&changedConnect != 0 || d.Err != nil && time.Now().After(p.after)) {
				h.remove(d)
				p.dev = nil
			}
			if connected && p.dev == nil {
				h.addAt(hub, i)
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(h.list), func(d *Device) bool { return slices.Contains(before, d) }), nil
}

// Watch calls f for each device, as soon as it is found, also for those that
// don't work. f mustn't wait: use a goroutine. Watch only returns if the bus
// fails.
func (h *Host) Watch(f func(d *Device)) error {
	list, err := h.Devices()
	for ; err == nil; list, err = h.Update() {
		for _, d := range list {
			f(d)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

func (d *Device) portStatus(port uint16) (uint32, error) {
	var b [4]byte
	n, err := d.ControlIn(0x23, 0, 0, port, b[:])
	if err == nil && n < 4 {
		err = errShort
	}
	return uint32(le16(b[:])) | uint32(le16(b[2:]))<<16, err
}

func (d *Device) resetHubPort(port uint16) (speed Speed, ok bool, err error) {
	s, err := d.portStatus(port)
	if err != nil || s&statusConnected == 0 {
		return 0, false, err
	}
	if err := d.request(0x23, 1, portConnected, port); err != nil {
		return 0, false, err
	}
	if err := d.request(0x23, 3, portReset, port); err != nil {
		return 0, false, err
	}
	for start := time.Now(); s&changedReset == 0; {
		if time.Since(start) > 500*time.Millisecond {
			return 0, false, ErrTimeout
		}
		time.Sleep(10 * time.Millisecond)
		if s, err = d.portStatus(port); err != nil {
			return 0, false, err
		}
	}
	if err := d.request(0x23, 1, portResetDone, port); err != nil {
		return 0, false, err
	}
	if s&statusConnected == 0 {
		return 0, false, nil // pulled out meanwhile
	}
	if s&statusEnabled == 0 {
		return 0, false, ErrBus
	}
	time.Sleep(10 * time.Millisecond) // the device's time to recover
	switch {
	case s&statusHigh != 0:
		return High, true, nil
	case s&statusLow != 0:
		return Low, true, nil
	}
	return Full, true, nil
}
