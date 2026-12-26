// SPDX-License-Identifier: GPL-2.0-only

// Package aic8800 talks to the AIC8800DC, the Wi-Fi and Bluetooth chip of the
// Luckfox Lyra Zero W. It loads the firmware, starts the radio, finds
// networks, connects to one and passes Ethernet frames.
//
// It is based on AICSemi's Linux driver and under the same license, the GPL.
// That then also goes for programs that contain it.
package aic8800

import (
	"encoding/binary"
	"errors"
	"time"

	"tinygo_rk3506/usb"
)

const (
	vendor  = 0xA69C
	product = 0x88DC

	typeCommand = 0x11 // a command, or the answer to one
	typeSent    = 0x12 // a frame was sent
	typeConfig  = 0x10 // set in all types that aren't network data
	driverTask  = 100  // our number as the sender of messages

	taskDebug  = 1
	memRead    = taskDebug<<10 + 0
	memReadAck = taskDebug<<10 + 1
)

var (
	ErrNotFound = errors.New("aic8800: no AIC8800DC on the USB bus")
	errAnswer   = errors.New("aic8800: no answer from the chip")
	errFormat   = errors.New("aic8800: damaged answer")
)

// link is the part of usb.Device that Chip needs.
type link interface {
	Send(e usb.Endpoint, data []byte, timeout time.Duration) error
	Receive(e usb.Endpoint, data []byte, timeout time.Duration) (int, error)
}

type Chip struct {
	link link
	out  usb.Endpoint   // for commands
	data usb.Endpoint   // for network data
	in   []usb.Endpoint // one is for answers and one for network data
	buf  []byte
	busy int // how many transfers in a row were network data

	phy     uint32                        // the version of the radio's digital part
	station uint8                         // the number of our network interface
	event   func(id uint16, param []byte) // gets the messages that aren't an awaited answer
	address [6]byte
	network

	// Trace, if set, is called with the name of each step of Start, and when
	// Connect has to try again.
	Trace func(step string)
}

// Open finds the chip among the devices and gets it ready for commands.
func Open(devices []*usb.Device) (*Chip, error) {
	for _, d := range devices {
		if d.Vendor != vendor || d.Product != product {
			continue
		}
		if d.Err != nil {
			return nil, d.Err
		}
		c := &Chip{link: d, buf: make([]byte, 4096)}
		for _, i := range d.Interfaces {
			if i.Class != 0xFF { // the others are Bluetooth
				continue
			}
			for _, e := range i.Endpoints {
				switch {
				case e.Type != usb.Bulk || e.MaxPacket != 512:
				case e.Address&0x80 != 0:
					c.in = append(c.in, e)
				default:
					c.data, c.out = c.out, e // the last one is for commands
				}
			}
		}
		if c.data.Address == 0 || len(c.in) < 2 {
			return nil, errors.New("aic8800: the chip has no Wi-Fi interface")
		}
		return c, d.Configure()
	}
	return nil, ErrNotFound
}

// ReadMemory reads a 32-bit word of the chip's memory or registers.
func (c *Chip) ReadMemory(addr uint32) (uint32, error) {
	answer, err := c.command(taskDebug, memRead, binary.LittleEndian.AppendUint32(nil, addr), memReadAck)
	if err != nil {
		return 0, err
	}
	if len(answer) < 8 || binary.LittleEndian.Uint32(answer) != addr {
		return 0, errFormat
	}
	return binary.LittleEndian.Uint32(answer[4:]), nil
}

// ID returns the chip's revision and that of the program in its ROM. They
// decide which firmware it needs.
func (c *Chip) ID() (chip, rom uint8, err error) {
	v, err := c.ReadMemory(0x4050_0000)
	if err != nil {
		return 0, 0, err
	}
	r, err := c.ReadMemory(0x0000_0020)
	return uint8(v >> 16), uint8(r), err
}

// command sends a message and returns the parameters of the answer whose
// number is ack. They are valid until the next command.
func (c *Chip) command(task, id uint16, param []byte, ack uint16) ([]byte, error) {
	le := binary.LittleEndian
	m := make([]byte, 0, 16+len(param)+1)
	m = le.AppendUint16(m, uint16(12+len(param))) // counts from the message on, plus 4
	m = append(m, typeCommand, 0, 0, 0, 0, 0)
	m = le.AppendUint16(m, id)
	m = le.AppendUint16(m, task)
	m = le.AppendUint16(m, driverTask)
	m = le.AppendUint16(m, uint16(len(param)))
	m = append(m, param...)
	if err := c.send(c.out, m); err != nil {
		return nil, err
	}
	var answer []byte
	for start := time.Now(); time.Since(start) < 4*time.Second; {
		err := c.receive(func(id uint16, param []byte) {
			if id == ack && answer == nil {
				answer = param
			} else {
				c.message(id, param)
			}
		})
		if answer != nil || err != nil {
			return answer, err
		}
	}
	return nil, errAnswer
}

// send sends a transfer, which ends with a packet that isn't full.
func (c *Chip) send(e usb.Endpoint, m []byte) error {
	err := c.link.Send(e, m, time.Second)
	if err == nil && len(m)%e.MaxPacket == 0 {
		err = c.link.Send(e, nil, time.Second)
	}
	return err
}

// message gets each message that nobody waits for.
func (c *Chip) message(id uint16, param []byte) {
	if c.event != nil {
		c.event(id, param)
	}
	c.networkMessage(id, param)
}

// Numbers of our own for what isn't a message.
const (
	idData = 0xFFFF // a record with network data
	idSent = 0xFFFE // the chip has sent a frame that it should tell us about
)

// receive calls handle for each message in the next transfer from the chip, if
// one comes soon. The parameters are valid until the next receive.
func (c *Chip) receive(handle func(id uint16, param []byte)) error {
	if c.busy >= 8 { // give the messages a chance too
		c.busy = 0
		for i := 1; i < len(c.in); i++ {
			if ok, err := c.receiveFrom(i, 200*time.Microsecond, handle); ok || err != nil {
				return err
			}
		}
	}
	for i := range c.in {
		if ok, err := c.receiveFrom(i, 2*time.Millisecond, handle); ok || err != nil {
			return err
		}
	}
	return nil
}

func (c *Chip) receiveFrom(i int, timeout time.Duration, handle func(id uint16, param []byte)) (bool, error) {
	e := c.in[i]
	n, err := c.link.Receive(e, c.buf, timeout)
	if err == usb.ErrTimeout && n > 0 { // the time ended in the middle
		var more int
		more, err = c.link.Receive(e, c.buf[n:], 100*time.Millisecond)
		n += more
	}
	if err != nil && err != usb.ErrTimeout {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	c.in[0], c.in[i] = c.in[i], c.in[0] // ask there first next time
	if n > 2 && c.buf[2]&typeConfig == 0 {
		c.busy++
	} else {
		c.busy = 0
	}
	return true, messages(c.buf[:n], handle)
}

// messages calls handle for each message in a transfer, which can hold several
// records.
func messages(b []byte, handle func(id uint16, param []byte)) error {
	le := binary.LittleEndian
	for len(b) >= 4 {
		size, kind := int(le.Uint16(b)), b[2]
		if size == 0 {
			break
		}
		if kind&typeConfig == 0 {
			if dataHead+size > len(b) {
				return errFormat
			}
			handle(idData, b[:dataHead+size])
			break // it's always alone
		}
		if 4+size > len(b) {
			return errFormat
		}
		r := b[4 : 4+size]
		switch {
		case kind&0x7F == typeCommand && len(r) >= 12:
			// Number, receiver, sender, length, a fixed pattern; then the parameters.
			n := int(le.Uint16(r[6:]))
			if 12+n > len(r) {
				return errFormat
			}
			handle(le.Uint16(r), r[12:12+n:12+n])
		case kind&0x7F == typeSent:
			handle(idSent, r)
		}
		b = b[min(4+(size+3)&^3, len(b)):]
	}
	return nil
}
