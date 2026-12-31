// Package usb is a USB 2.0 host for the RK3506's second USB controller. On the
// Luckfox Lyra Zero W that one goes to a hub, which the Wi-Fi and Bluetooth
// chip is connected to.
//
// It works by polling and does one transfer at a time, so only one goroutine
// may use a Host and its devices.
package usb

import (
	"errors"
	"time"
)

var (
	ErrStall   = errors.New("usb: the device refused the request")
	ErrTimeout = errors.New("usb: no answer in time")
	ErrBus     = errors.New("usb: transmission error")
	ErrSplit   = errors.New("usb: slower devices behind a hub aren't supported")
	errShort   = errors.New("usb: the answer is too short")

	errEndpoint = errors.New("usb: wrong endpoint or buffer size")
)

type Speed uint8

const (
	High Speed = iota // 480 Mbit/s
	Full              // 12 Mbit/s
	Low               // 1.5 Mbit/s
)

func (s Speed) String() string {
	return [...]string{"480 Mbit/s", "12 Mbit/s", "1.5 Mbit/s"}[s]
}

// Endpoint types, as in Endpoint.Type.
const (
	Control     = 0
	Isochronous = 1
	Bulk        = 2
	Interrupt   = 3
)

// Packet IDs, as the controller numbers them.
const (
	pidData0 = 0
	pidData1 = 2
	pidSetup = 3
)

// pipe says where a transfer goes and which packet ID comes next.
type pipe struct {
	addr      uint8 // of the device
	ep        uint8 // endpoint number, without the direction
	in        bool
	kind      uint8
	maxPacket int
	speed     Speed
	pid       uint32
}

// bus is the controller. transfer returns the number of bytes moved, which for
// reading can be less than asked for, and moves p.pid on.
type bus interface {
	transfer(p *pipe, data []byte, timeout time.Duration) (int, error)
	// resetPort resets what is connected and returns its speed. ok is false
	// if there is nothing.
	resetPort() (s Speed, ok bool, err error)
}

// Host is a started controller.
type Host struct {
	bus  bus
	next uint8 // last address given out
}

type Endpoint struct {
	Address   uint8 // bit 7 is set if the device sends
	Type      uint8
	MaxPacket int
	Extra     int // packets per eighth of a millisecond beyond the first, for isochronous ones
}

type Interface struct {
	Number, Alternate         uint8
	Class, SubClass, Protocol uint8
	Endpoints                 []Endpoint
}

// Device is something connected to the bus.
type Device struct {
	Port         string // the ports it is behind: "1.2" is port 2 of the first hub
	Address      uint8
	Speed        Speed
	Vendor       uint16
	Product      uint16
	Release      uint16
	Class        uint8
	ConfigValue  uint8 // what Configure sends
	Interfaces   []Interface
	Config       []byte // the whole configuration descriptor
	Manufacturer string
	Name         string
	Err          error // why the rest isn't filled in, or a hub's devices are missing

	host *Host
	ep0  int           // largest packet of endpoint 0
	pids [2][16]uint32 // next packet ID by endpoint, for sending and receiving
}

// Devices resets the bus and returns what is connected, hubs included. A hub
// comes before what is connected to it. Devices from an earlier call stop
// working.
func (h *Host) Devices() ([]*Device, error) {
	h.next = 0
	return h.add(nil, "1", h.bus.resetPort)
}

// add resets a port and sets up the device there, if any, and what is behind
// it. An error means that the port doesn't work.
func (h *Host) add(list []*Device, port string, reset func() (Speed, bool, error)) ([]*Device, error) {
	speed, ok, err := reset()
	if err != nil || !ok {
		return list, err
	}
	d := &Device{Port: port, Speed: speed, host: h, ep0: 64}
	d.Err = d.identify()
	// If the AIC8800DC was in use before the reset, it still takes its new
	// address, but then leaves the bus and comes back. Wait for that.
	for start := time.Now(); d.Err != nil && d.Err != ErrSplit && time.Since(start) < 2*time.Second; {
		time.Sleep(100 * time.Millisecond) // also lets the plug settle
		if speed, ok, err = reset(); err == nil && ok {
			d = &Device{Port: port, Speed: speed, host: h, ep0: 64}
			d.Err = d.identify()
		}
	}
	list = append(list, d)
	if d.Err == nil && d.Class == 9 {
		list, d.Err = h.addHub(list, d)
	}
	return list, nil
}

func (d *Device) identify() error {
	if d.Speed != High {
		d.ep0 = 8 // until the device says more
	}
	var b [18]byte
	if err := d.descriptor(1, 0, 0, b[:8]); err != nil {
		return err
	}
	d.ep0 = int(b[7])
	if d.ep0 < 8 || d.ep0 > 64 {
		return errors.New("usb: bad packet size")
	}
	addr := d.host.next + 1
	if err := d.request(0x00, 5, uint16(addr), 0); err != nil {
		return err
	}
	d.host.next = addr
	d.Address = addr
	time.Sleep(10 * time.Millisecond) // it has 2 ms to change over
	if err := d.descriptor(1, 0, 0, b[:]); err != nil {
		return err
	}
	d.Class = b[4]
	d.Vendor, d.Product, d.Release = le16(b[8:]), le16(b[10:]), le16(b[12:])
	d.Manufacturer = d.text(b[14])
	d.Name = d.text(b[15])

	var head [9]byte
	if err := d.descriptor(2, 0, 0, head[:]); err != nil {
		return err
	}
	config := make([]byte, max(int(le16(head[2:])), len(head)))
	if err := d.descriptor(2, 0, 0, config); err != nil {
		return err
	}
	d.Config, d.ConfigValue = config, config[5]
	var err error
	d.Interfaces, err = parseConfig(config)
	return err
}

func le16(b []byte) uint16 { return uint16(b[0]) | uint16(b[1])<<8 }

// parseConfig reads the interfaces and endpoints from a configuration
// descriptor. It skips the kinds of descriptor that it doesn't know.
func parseConfig(b []byte) ([]Interface, error) {
	var list []Interface
	for len(b) > 0 {
		n := int(b[0])
		if n < 2 || n > len(b) {
			return list, errors.New("usb: damaged descriptor")
		}
		switch {
		case b[1] == 4 && n >= 9:
			list = append(list, Interface{Number: b[2], Alternate: b[3], Class: b[5], SubClass: b[6], Protocol: b[7]})
		case b[1] == 5 && n >= 7 && len(list) > 0:
			i := &list[len(list)-1]
			i.Endpoints = append(i.Endpoints, Endpoint{Address: b[2], Type: b[3] & 3, MaxPacket: int(le16(b[4:]) & 0x7FF), Extra: int(b[5] >> 3 & 3)})
		}
		b = b[n:]
	}
	return list, nil
}

// ControlIn asks the device for data on endpoint 0 and returns how many bytes
// it sent.
func (d *Device) ControlIn(requestType, request uint8, value, index uint16, data []byte) (int, error) {
	return d.control(requestType|0x80, request, value, index, data)
}

// ControlOut sends the device a request on endpoint 0, with data or nil.
func (d *Device) ControlOut(requestType, request uint8, value, index uint16, data []byte) error {
	_, err := d.control(requestType&0x7F, request, value, index, data)
	return err
}

func (d *Device) control(requestType, request uint8, value, index uint16, data []byte) (n int, err error) {
	if len(data) > 0xFFFF {
		return 0, errors.New("usb: too much data for a request")
	}
	setup := [8]byte{requestType, request, byte(value), byte(value >> 8),
		byte(index), byte(index >> 8), byte(len(data)), byte(len(data) >> 8)}
	in := requestType&0x80 != 0
	const timeout = time.Second
	p := pipe{addr: d.Address, kind: Control, maxPacket: d.ep0, speed: d.Speed, pid: pidSetup}
	if _, err = d.host.bus.transfer(&p, setup[:], timeout); err != nil {
		return 0, err
	}
	if len(data) > 0 {
		p.pid, p.in = pidData1, in
		if n, err = d.host.bus.transfer(&p, data, timeout); err != nil {
			return n, err
		}
	}
	// An empty packet the other way ends it.
	p.pid, p.in = pidData1, !in || len(data) == 0
	_, err = d.host.bus.transfer(&p, nil, timeout)
	return n, err
}

func (d *Device) request(requestType, request uint8, value, index uint16) error {
	return d.ControlOut(requestType, request, value, index, nil)
}

// descriptor fills b with the start of a descriptor.
func (d *Device) descriptor(kind, number uint8, language uint16, b []byte) error {
	n, err := d.ControlIn(0x80, 6, uint16(kind)<<8|uint16(number), language, b)
	if err == nil && (n < len(b) || b[1] != kind) {
		err = errShort
	}
	return err
}

// text returns one of the device's names. Some devices have none, and none
// matter enough to fail.
func (d *Device) text(number uint8) string {
	if number == 0 {
		return ""
	}
	var b [255]byte
	n, err := d.ControlIn(0x80, 6, 3<<8, 0, b[:]) // its languages
	if err != nil || n < 4 {
		return ""
	}
	n, err = d.ControlIn(0x80, 6, 3<<8|uint16(number), le16(b[2:]), b[:])
	if err != nil || n < 2 {
		return ""
	}
	var s []rune
	for i := 2; i+1 < min(n, int(b[0])); i += 2 {
		c := rune(le16(b[i:]))
		if c < ' ' || c >= 0xD800 && c < 0xE000 {
			c = '?'
		}
		s = append(s, c)
	}
	return string(s)
}

// Configure turns the device's interfaces on. Devices leaves them off.
func (d *Device) Configure() error {
	d.pids = [2][16]uint32{} // pidData0, as in the device
	return d.request(0x00, 9, uint16(d.ConfigValue), 0)
}

// SetInterface chooses one of the ways in which an interface can work.
func (d *Device) SetInterface(number, alternate uint8) error {
	return d.request(0x01, 11, uint16(alternate), uint16(number))
}

// Send writes data to a bulk endpoint. It doesn't mark the end: a device that
// expects a packet that isn't full after the last one needs a Send of nothing
// if the length is a multiple of the packet size.
func (d *Device) Send(e Endpoint, data []byte, timeout time.Duration) error {
	if e.Address&0x80 != 0 {
		return errEndpoint
	}
	_, err := d.bulk(e, data, timeout)
	return err
}

// Receive reads from a bulk endpoint until data is full or a packet that isn't
// full ends it. With ErrTimeout, what had arrived is in data and counted.
func (d *Device) Receive(e Endpoint, data []byte, timeout time.Duration) (int, error) {
	if e.Address&0x80 == 0 || e.MaxPacket == 0 || len(data) == 0 || len(data)%e.MaxPacket != 0 {
		return 0, errEndpoint // half a packet can't be read
	}
	return d.bulk(e, data, timeout)
}

func (d *Device) bulk(e Endpoint, data []byte, timeout time.Duration) (int, error) {
	if e.Type != Bulk || e.MaxPacket == 0 {
		return 0, errEndpoint
	}
	pid := &d.pids[e.Address>>7][e.Address&15]
	p := pipe{addr: d.Address, ep: e.Address & 15, in: e.Address&0x80 != 0, kind: Bulk,
		maxPacket: e.MaxPacket, speed: d.Speed, pid: *pid}
	n, err := d.host.bus.transfer(&p, data, timeout)
	*pid = p.pid
	return n, err
}
