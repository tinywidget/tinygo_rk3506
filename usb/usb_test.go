package usb

import (
	"strconv"
	"testing"
	"time"
)

// fakeBus has a hub with four ports: a high-speed device on port 1 and a
// full-speed one, which can't be reached, on port 3.
type fakeBus struct {
	t       *testing.T
	setup   [8]byte
	reset   int // the hub port that was reset last
	hubAddr uint8
	devAddr uint8
	away    int // after its first address, the device is gone for so many looks
	left    bool
}

var (
	hubDesc   = []byte{18, 1, 0, 2, 9, 0, 1, 64, 0x34, 0x12, 0x78, 0x56, 0, 1, 0, 0, 0, 1}
	hubConfig = []byte{9, 2, 25, 0, 1, 1, 0, 0xE0, 50, 9, 4, 0, 0, 1, 9, 0, 0, 0, 7, 5, 0x81, 3, 1, 0, 12}
	devDesc   = []byte{18, 1, 0, 2, 0xEF, 2, 1, 64, 0x9C, 0xA6, 0xDC, 0x88, 0, 1, 1, 2, 0, 1}
	// The unknown descriptor (type 11) in the middle has to be skipped.
	devConfig = []byte{9, 2, 40, 0, 1, 7, 0, 0x80, 50, 8, 11, 0, 2, 0xE0, 1, 1, 0,
		9, 4, 2, 0, 2, 0xFF, 0xFF, 0xFF, 0, 7, 5, 0x01, 2, 0, 2, 0, 7, 5, 0x82, 2, 0, 2, 0}
)

func (f *fakeBus) resetPort() (Speed, bool, error) { return High, true, nil }

func (f *fakeBus) transfer(p *pipe, data []byte, _ time.Duration) (int, error) {
	if p.speed != High {
		return 0, ErrSplit
	}
	if p.pid == pidSetup {
		if f.away > 0 && p.addr != 0 && p.addr == f.devAddr {
			f.left = true
			return 0, ErrBus
		}
		copy(f.setup[:], data)
		return 8, nil
	}
	s := f.setup
	value := le16(s[2:])
	isHub := p.addr == f.hubAddr && f.reset == 0 || p.addr == f.hubAddr && p.addr != 0
	if len(data) == 0 { // the end of a request
		switch {
		case s[0] == 0 && s[1] == 5 && f.reset == 0:
			f.hubAddr = uint8(value)
		case s[0] == 0 && s[1] == 5:
			f.devAddr = uint8(value)
		case s[0] == 0x23 && s[1] == 3 && value == portReset:
			f.reset = int(s[4])
		}
		return 0, nil
	}
	pick := func(hub, dev []byte) []byte {
		if isHub {
			return hub
		}
		return dev
	}
	var answer []byte
	switch {
	case s[0] == 0x80 && s[1] == 6 && value>>8 == 1:
		answer = pick(hubDesc, devDesc)
	case s[0] == 0x80 && s[1] == 6 && value>>8 == 2:
		answer = pick(hubConfig, devConfig)
	case s[0] == 0x80 && s[1] == 6 && value == 3<<8:
		answer = []byte{4, 3, 9, 4}
	case s[0] == 0x80 && s[1] == 6 && value>>8 == 3:
		answer = []byte{6, 3, 'H', 0, 'i', 0}
	case s[0] == 0xA0 && s[1] == 6:
		answer = []byte{9, 0x29, 4, 0, 0, 1, 0, 0, 0xFF}
	case s[0] == 0xA3 && s[1] == 0:
		answer = []byte{0, 1, 0, 0}
		if f.left && s[4] == 1 && f.away > 0 {
			f.away--
			break
		}
		if s[4] == 1 || s[4] == 3 {
			answer = []byte{3, 1, 1, 0}
			if s[4] == 1 {
				answer[1] |= 4
			}
			if f.reset == int(s[4]) {
				answer[2] |= 16
			}
		}
	default:
		f.t.Errorf("unexpected request % x", s)
		return 0, ErrStall
	}
	return copy(data, answer), nil
}

func TestDevices(t *testing.T) {
	t.Parallel()
	h := &Host{bus: &fakeBus{t: t}}
	for range 2 { // a second time has to work as well
		h.bus = &fakeBus{t: t}
		list, err := h.Devices()
		if err != nil || len(list) != 3 {
			t.Fatal(len(list), err)
		}
		hub, radio, slow := list[0], list[1], list[2]
		if hub.Err != nil || hub.Port != "1" || hub.Address != 1 || hub.Class != 9 {
			t.Errorf("hub: %+v", hub)
		}
		if radio.Err != nil || radio.Port != "1.1" || radio.Address != 2 || radio.Vendor != 0xA69C ||
			radio.Product != 0x88DC || radio.Name != "Hi" || radio.ConfigValue != 7 {
			t.Errorf("radio: %+v", radio)
		}
		if len(radio.Interfaces) != 1 || len(radio.Interfaces[0].Endpoints) != 2 ||
			radio.Interfaces[0].Endpoints[1] != (Endpoint{Address: 0x82, Type: Bulk, MaxPacket: 512}) {
			t.Errorf("interfaces: %+v", radio.Interfaces)
		}
		if slow.Port != "1.3" || slow.Speed != Full || slow.Err != ErrSplit {
			t.Errorf("slow: %+v", slow)
		}
	}
}

func TestDeviceLeaves(t *testing.T) {
	t.Parallel()
	for away, want := range map[int]error{1: nil, 5: nil, 1000: ErrBus} {
		t.Run(strconv.Itoa(away), func(t *testing.T) {
			t.Parallel() // they mostly wait
			h := &Host{bus: &fakeBus{t: t, away: away}}
			list, err := h.Devices()
			if err != nil || len(list) != 3 {
				t.Fatal(len(list), err)
			}
			if radio := list[1]; radio.Err != want || want == nil && radio.Product != 0x88DC {
				t.Errorf("%+v", radio)
			}
		})
	}
}

func TestDamagedConfig(t *testing.T) {
	for _, b := range [][]byte{{0, 2}, {1}, {9, 4, 0}, {9, 2, 0, 0, 0, 0, 0, 0, 0, 200, 4}} {
		if _, err := parseConfig(b); err == nil {
			t.Errorf("% x: no error", b)
		}
	}
}
