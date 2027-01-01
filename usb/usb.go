// Package usb is a USB 2.0 host for the RK3506's second USB controller. On the
// Luckfox Lyra Zero W that one goes to a hub, which the Wi-Fi and Bluetooth
// chip is connected to.
//
// Goroutines can use different devices at the same time. Waiting is done with
// time.Sleep, so a goroutine that works for long has to let the others run.
package usb

import (
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"
)

var (
	ErrStall   = errors.New("usb: the device refused the request")
	ErrTimeout = errors.New("usb: no answer in time")
	ErrBus     = errors.New("usb: transmission error")
	ErrNothing = errors.New("usb: the device has nothing to say")
	ErrGone    = errors.New("usb: the device was disconnected")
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
	hub, port uint8 // of the hub that translates for a slower device, or 0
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
	mu   sync.Mutex // held while looking for devices
	list []*Device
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

	host         *Host
	hub, hubPort uint8 // as in pipe
	gone         bool
	mu           sync.Mutex    // held during a request
	ep0          int           // largest packet of endpoint 0
	pids         [2][16]uint32 // next packet ID by endpoint, for sending and receiving
	ports        []port        // of a hub
}

// Gone returns whether the device was disconnected, or the bus was reset.
func (d *Device) Gone() bool { return d.gone }

// Devices resets the bus and returns what is connected, hubs included. A hub
// comes before what is connected to it. Devices from before stop working.
func (h *Host) Devices() ([]*Device, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range h.list {
		d.gone = true
	}
	h.list = nil
	_, err := h.add(nil, 0, h.bus.resetPort)
	return slices.Clone(h.list), err
}

// add resets a port and sets up the device there, if any, and what is behind
// it. An error means that the port doesn't work.
func (h *Host) add(at *Device, port int, reset func() (Speed, bool, error)) (*Device, error) {
	speed, ok, err := reset()
	if err != nil || !ok {
		return nil, err
	}
	d := h.device(at, port, speed)
	d.Err = d.identify()
	// If the AIC8800DC was in use before the reset, it still takes its new
	// address, but then leaves the bus and comes back. Wait for that.
	for start := time.Now(); d.Err != nil && time.Since(start) < 2*time.Second; {
		time.Sleep(100 * time.Millisecond) // also lets the plug settle
		if speed, ok, err = reset(); err == nil && ok {
			d = h.device(at, port, speed)
			d.Err = d.identify()
		}
	}
	h.list = append(h.list, d)
	if d.Err == nil && d.Class == 9 {
		d.Err = h.addHub(d)
	}
	return d, nil
}

// device returns one that isn't set up yet, at a port of a hub or, if that is
// nil, of the controller.
func (h *Host) device(at *Device, port int, speed Speed) *Device {
	d := &Device{Port: "1", Speed: speed, host: h, ep0: 64}
	if at != nil {
		d.Port = at.Port + "." + strconv.Itoa(port)
		if speed != High {
			d.hub, d.hubPort = at.hub, at.hubPort
			if at.Speed == High {
				d.hub, d.hubPort = at.Address, uint8(port)
			}
		}
	}
	return d
}

// free returns an address that no device has, or 0.
func (h *Host) free() uint8 {
	for a := uint8(1); a < 128; a++ {
		if !slices.ContainsFunc(h.list, func(d *Device) bool { return d.Address == a }) {
			return a
		}
	}
	return 0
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
	addr := d.host.free()
	if addr == 0 {
		return errors.New("usb: too many devices")
	}
	if err := d.request(0x00, 5, uint16(addr), 0); err != nil {
		return err
	}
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
	d.mu.Lock()
	defer d.mu.Unlock()
	for try := 1; ; try++ {
		n, err = d.tryControl(setup[:], requestType&0x80 != 0, data)
		if err != ErrBus || try == 3 || d.Speed == High || d.gone {
			return n, err
		}
		time.Sleep(time.Millisecond)
	}
}

func (d *Device) tryControl(setup []byte, in bool, data []byte) (n int, err error) {
	const timeout = time.Second
	p := d.pipe(0, Control, d.ep0)
	p.pid = pidSetup
	if _, err = d.transfer(&p, setup, timeout); err != nil {
		return 0, err
	}
	if len(data) > 0 {
		p.pid, p.in = pidData1, in
		if n, err = d.transfer(&p, data, timeout); err != nil {
			return n, err
		}
	}
	// An empty packet the other way ends it.
	p.pid, p.in = pidData1, !in || len(data) == 0
	_, err = d.transfer(&p, nil, timeout)
	return n, err
}

func (d *Device) pipe(address, kind uint8, maxPacket int) pipe {
	return pipe{addr: d.Address, ep: address & 15, in: address&0x80 != 0, kind: kind, maxPacket: maxPacket,
		speed: d.Speed, hub: d.hub, port: d.hubPort}
}

func (d *Device) transfer(p *pipe, data []byte, timeout time.Duration) (int, error) {
	if d.gone {
		return 0, ErrGone
	}
	n, err := d.host.bus.transfer(p, data, timeout)
	if err != nil && d.gone {
		err = ErrGone
	}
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
	if e.Type != Bulk {
		return 0, errEndpoint
	}
	return d.move(e, data, timeout)
}

func (d *Device) move(e Endpoint, data []byte, timeout time.Duration) (int, error) {
	if e.MaxPacket == 0 {
		return 0, errEndpoint
	}
	pid := &d.pids[e.Address>>7][e.Address&15]
	p := d.pipe(e.Address, e.Type, e.MaxPacket)
	p.pid = *pid
	n, err := d.transfer(&p, data, timeout)
	*pid = p.pid
	return n, err
}

// Interrupt moves data to or from an interrupt endpoint. It returns ErrNothing
// if the device has nothing to say, or doesn't take data now. For reading, the
// length of data has to be a multiple of the packet size.
func (d *Device) Interrupt(e Endpoint, data []byte) (int, error) {
	if e.Type != Interrupt || e.MaxPacket == 0 || e.Address&0x80 != 0 && (len(data) == 0 || len(data)%e.MaxPacket != 0) {
		return 0, errEndpoint
	}
	return d.move(e, data, 20*time.Millisecond)
}

// Resume makes an endpoint go on after ErrStall.
func (d *Device) Resume(e Endpoint) error {
	d.pids[e.Address>>7][e.Address&15] = pidData0
	return d.request(0x02, 1, 0, uint16(e.Address))
}
