package usb

import (
	"strconv"
	"time"
)

// Features and status bits of a hub's port.
const (
	portReset       = 4
	portPower       = 8
	portConnected   = 16 // the "has changed" ones, to clear
	portResetDone   = 20
	statusConnected = 1 << 0
	statusEnabled   = 1 << 1
	statusLow       = 1 << 9
	statusHigh      = 1 << 10
	changedReset    = 1 << 20
)

// addHub turns a hub's ports on and adds what is connected to them.
func (h *Host) addHub(list []*Device, hub *Device) ([]*Device, error) {
	if err := hub.Configure(); err != nil {
		return list, err
	}
	var b [9]byte
	n, err := hub.ControlIn(0x20, 6, 0x29<<8, 0, b[:])
	if err != nil {
		return list, err
	}
	if n < 7 {
		return list, errShort
	}
	ports := uint16(b[2])
	for p := uint16(1); p <= ports; p++ {
		if err := hub.request(0x23, 3, portPower, p); err != nil {
			return list, err
		}
	}
	// The hub says how long its power takes, in steps of 2 ms. Devices may
	// take 100 ms more to show up, and then need 100 ms of rest.
	time.Sleep(time.Duration(b[5])*2*time.Millisecond + 200*time.Millisecond)
	for p := uint16(1); p <= ports; p++ {
		port := hub.Port + "." + strconv.Itoa(int(p))
		var err error
		list, err = h.add(list, port, func() (Speed, bool, error) { return hub.resetHubPort(p) })
		if err != nil {
			// Something is there but doesn't start. Go on with the others.
			list = append(list, &Device{Port: port, Err: err, host: h})
		}
	}
	return list, nil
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
