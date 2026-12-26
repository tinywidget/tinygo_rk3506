// SPDX-License-Identifier: GPL-2.0-only

package aic8800

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

const (
	taskSM = 6 // connecting

	smConnect       = taskSM<<10 + 0
	smConnected     = taskSM<<10 + 2
	smDisconnect    = taskSM<<10 + 3
	smDisconnected  = taskSM<<10 + 5
	mePort          = taskME<<10 + 4
	macAddKey       = 36
	cipherCCMP      = 2
	noStation       = 0xFF
	dataHead        = 60 // bytes before received network data
	etherTypeEAPOL  = 0x888E
	maxFrame        = 1514
	maxQueued       = 64
	snapHead        = "\xAA\xAA\x03\x00\x00\x00"
	connectTimeout  = 10 * time.Second
	passwordTimeout = 6 * time.Second
)

var (
	ErrNoNetwork    = errors.New("aic8800: no network with that name")
	ErrUnsupported  = errors.New("aic8800: the network needs a kind of login that isn't supported")
	ErrPassword     = errors.New("aic8800: the login failed, probably because of the password")
	ErrDisconnected = errors.New("aic8800: not connected")
	errFrame        = errors.New("aic8800: bad frame size")
	errRandom       = errors.New("aic8800: no random numbers")
)

// RefusedError means that an access point didn't let us join, before the
// password mattered.
type RefusedError struct {
	Code uint16 // from the standard; 1 is without a reason
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("aic8800: the access point refused, code %d", e.Code)
}

// random fills b, with the chip's generator on the board.
var random = func(b []byte) error { return errRandom }

// Random fills b with numbers fit for keys, from the RK3506's generator.
func Random(b []byte) error { return random(b) }

// network is the part of Chip about the connection.
type network struct {
	login     *login // nil in an open network
	answered  bool   // the chip has tried to connect
	status    uint16 // 0 if that worked, or the standard's code
	linked    bool   // the access point has accepted us
	ready     bool   // logged in too
	reason    uint16 // the standard's code for why it ended
	ap        [6]byte
	apStation uint8 // the chip's number for the access point
	qos       bool
	sent      uint32   // number of the last frame that the chip has told us about
	number    uint32   // and that we have asked about
	keys      [][]byte // EAPOL frames to be handled
	frames    [][]byte // Ethernet frames for Receive
}

// Connect looks for the strongest access point of a network and logs in.
// It can do WPA2 with a password, and networks without one if password is "".
func (c *Chip) Connect(name, password string) (Network, error) {
	if len(name) == 0 || len(name) > 32 {
		return Network{}, ErrNoNetwork
	}
	if c.linked {
		if err := c.Disconnect(); err != nil {
			return Network{}, err
		}
	}
	last := ErrNoNetwork
	for try := 0; try < 4; try++ {
		all, err := c.Scan()
		if err != nil {
			return Network{}, err
		}
		for _, n := range all {
			if n.Name != name {
				continue
			}
			r := rsn{}
			if n.rsn != "" {
				r = parseRSN([]byte(n.rsn[2:]))
			}
			// Don't fall for an open network with the name of a protected one.
			open := n.Security == NoSecurity && password == ""
			if !open && (password == "" || !r.plainPSK || !r.ccmp || r.group != 4 || r.needsPMF) {
				return n, ErrUnsupported
			}
			if !open && (len(password) < 8 || len(password) > 63) {
				return n, ErrPassword
			}
			err := c.join(n, password)
			if refused := (*RefusedError)(nil); !errors.As(err, &refused) {
				return n, err
			}
			if c.Trace != nil {
				c.Trace(err.Error())
			}
			last = err // that can pass, so look and try again
			break
		}
	}
	return Network{}, last
}

func (c *Chip) join(n Network, password string) error {
	c.network = network{ap: n.BSSID, sent: c.sent, number: c.number}
	le := binary.LittleEndian
	m := make([]byte, 320)
	m[0] = byte(len(n.Name))
	copy(m[1:], n.Name)
	copy(m[34:], n.BSSID[:])
	le.PutUint16(m[40:], uint16(2407+5*n.Channel))
	m[61] = c.station
	if password != "" {
		nonce := make([]byte, 32)
		if err := random(nonce); err != nil {
			return err
		}
		c.login = &login{pmk: passwordKey(password, n.Name), ap: n.BSSID, own: c.address, nonce: nonce, rsn: n.rsn}
		m[48] = 1<<0 | 1<<3 // we do the login; it's WPA
		m[52], m[53] = etherTypeEAPOL>>8, etherTypeEAPOL&0xFF
		le.PutUint16(m[54:], uint16(len(ourRSN)))
		copy(m[64:], ourRSN)
	}
	a, err := c.request(taskSM, smConnect, m)
	if err != nil {
		return err
	}
	if len(a) < 1 || a[0] != 0 {
		return errRefused
	}
	if err := c.wait(connectTimeout, func() bool { return c.answered }); err != nil {
		return err
	}
	if !c.answered {
		return errAnswer
	}
	if !c.linked {
		return &RefusedError{c.status}
	}
	if c.login == nil {
		c.ready = true
		return nil
	}
	err = c.wait(passwordTimeout, func() bool { return c.ready || !c.linked })
	if err == nil && !c.ready {
		err = ErrDisconnected
		if c.login.started {
			err = ErrPassword
		}
	}
	if err != nil && c.linked {
		c.Disconnect()
	}
	return err
}

// Disconnect leaves the network.
func (c *Chip) Disconnect() error {
	c.ready = false
	_, err := c.request(taskSM, smDisconnect, []byte{3, 0, c.station, 0}) // "leaving"
	c.linked = false
	return err
}

// wait handles what comes from the chip until done, or for a time.
func (c *Chip) wait(d time.Duration, done func() bool) error {
	for start := time.Now(); !done() && time.Since(start) < d; {
		if err := c.receive(c.message); err != nil {
			return err
		}
		if err := c.handleKeys(); err != nil {
			return err
		}
		time.Sleep(100 * time.Microsecond)
	}
	return nil
}

// networkMessage gets what the chip sends by itself. It mustn't send commands,
// since it may run while one waits for its answer.
func (c *Chip) networkMessage(id uint16, p []byte) {
	le := binary.LittleEndian
	switch id {
	case idData:
		c.parseData(p)
	case idSent:
		if len(p) >= 8 {
			c.sent = le.Uint32(p[4:])
		}
	case smConnected:
		if len(p) < 13 {
			return
		}
		c.answered, c.status = true, le.Uint16(p)
		if c.status == 0 {
			c.linked, c.apStation, c.qos = true, p[10], p[12] != 0
		}
	case smDisconnected:
		c.linked, c.ready = false, false
		if len(p) >= 2 {
			c.reason = le.Uint16(p)
		}
	}
}

// handleKeys answers the access point's key messages.
func (c *Chip) handleKeys() error {
	for len(c.keys) > 0 && c.linked && c.login != nil {
		f := c.keys[0]
		c.keys = c.keys[1:]
		reply, keys, err := c.login.handle(f)
		if err == errDowngrade {
			return err
		}
		if err != nil || reply == nil {
			continue // anyone can send such a frame; the right one may follow
		}
		frame := append(append(append([]byte{}, c.ap[:]...), c.address[:]...), etherTypeEAPOL>>8, etherTypeEAPOL&0xFF)
		if err := c.sendFrame(append(frame, reply...), true); err != nil {
			return err
		}
		if keys.pairwise == nil && keys.group == nil {
			continue
		}
		// The reply has to be out before the new key counts.
		for start := time.Now(); c.sent != c.number && time.Since(start) < 200*time.Millisecond; {
			if err := c.receive(c.message); err != nil {
				return err
			}
		}
		if keys.pairwise != nil {
			if err := c.addKey(c.apStation, 0, keys.pairwise); err != nil {
				return err
			}
		}
		if keys.group != nil {
			if err := c.addKey(noStation, keys.groupID, keys.group); err != nil {
				return err
			}
		}
		if !c.ready {
			if _, err := c.request(taskME, mePort, []byte{c.apStation, 1}); err != nil {
				return err
			}
			c.ready = c.linked
		}
	}
	return nil
}

func (c *Chip) addKey(station, id uint8, key []byte) error {
	m := make([]byte, 44)
	m[0], m[1] = id, station
	m[4] = byte(len(key))
	copy(m[8:40], key)
	m[40], m[41] = cipherCCMP, c.station
	if station != noStation {
		m[43] = 1
	}
	a, err := c.request(taskMAC, macAddKey, m)
	if err == nil && (len(a) < 1 || a[0] != 0) {
		err = errRefused
	}
	return err
}

// Send sends an Ethernet frame, without its checksum.
func (c *Chip) Send(frame []byte) error {
	if !c.ready {
		return ErrDisconnected
	}
	return c.sendFrame(frame, false)
}

func (c *Chip) sendFrame(frame []byte, tell bool) error {
	if len(frame) < 14 || len(frame) > maxFrame {
		return errFrame
	}
	const head = 4 + 28
	size := (head + len(frame) - 14 + 3) &^ 3
	m := make([]byte, size)
	le := binary.LittleEndian
	le.PutUint16(m, uint16(size))
	m[2] = 1 // network data
	d := m[4:]
	le.PutUint16(d, uint16(len(frame)-14))
	if tell { // when it's sent
		c.number = (c.number + 1) % 64
		le.PutUint32(d[4:], 1<<31|c.number)
	}
	copy(d[8:22], frame) // addresses and type
	d[22] = 1            // the queue for normal traffic
	if !c.qos {
		d[23] = 0xFF
	}
	d[24], d[25] = c.station, c.apStation
	copy(m[head:], frame[14:])
	return c.send(c.data, m)
}

// Receive returns the next Ethernet frame, or nil if none comes in time. It
// also answers when the network changes its keys, so call it regularly.
func (c *Chip) Receive(timeout time.Duration) ([]byte, error) {
	if len(c.frames) == 0 {
		if err := c.wait(timeout, func() bool { return len(c.frames) > 0 || !c.ready }); err != nil {
			return nil, err
		}
	}
	if len(c.frames) > 0 {
		f := c.frames[0]
		c.frames = c.frames[1:]
		return f, nil
	}
	if !c.ready {
		return nil, ErrDisconnected
	}
	return nil, nil
}

// parseData takes a record with network data: 60 bytes from the chip, then
// the frame as it was in the air, but decrypted. Frames in several pieces are
// left out, and the chip may pass frames in another order than they were sent.
func (c *Chip) parseData(b []byte) {
	const (
		unencrypted = 0
		ccmp        = 3
	)
	if len(b) < dataHead+24 || b[48]&(1<<1) != 0 { // that bit: not network data
		return
	}
	how, f := b[36]>>2&7, b[dataHead:]
	if f[0]&0x4C != 0x08 || f[1]&3 != 2 || f[1]&4 != 0 || f[22]&0xF != 0 {
		return // without data, not from an access point, or in pieces
	}
	head, together := 24, false
	if f[0]&0x80 != 0 {
		if len(f) < 26 {
			return
		}
		together = f[24]&0x80 != 0 // several frames in one
		head += 2
		if f[1]&0x80 != 0 {
			head += 4
		}
	}
	switch how {
	case ccmp:
		head += 8
	case unencrypted:
		if f[1]&0x40 != 0 {
			return // the chip has no key for it
		}
	default:
		return
	}
	if len(f) < head {
		return
	}
	to, from, d := f[4:10], f[16:22], f[head:]
	if !together {
		c.queue(to, from, d, how == ccmp)
		return
	}
	if bytes.HasPrefix(d, []byte(snapHead)) {
		return // an attack that makes one frame look like several
	}
	for len(d) >= 14 {
		n := int(binary.BigEndian.Uint16(d[12:]))
		if 14+n > len(d) {
			return
		}
		c.queue(d[:6], d[6:12], d[14:14+n], how == ccmp)
		d = d[min((14+n+3)&^3, len(d)):]
	}
}

// queue makes an Ethernet frame of d, which starts with a SNAP header.
func (c *Chip) queue(to, from, d []byte, encrypted bool) {
	if len(d) < 8 || string(d[:6]) != snapHead {
		return
	}
	if d[6] == etherTypeEAPOL>>8 && d[7] == etherTypeEAPOL&0xFF {
		if bytes.Equal(from, c.ap[:]) && len(c.keys) < 8 {
			c.keys = append(c.keys, bytes.Clone(d[8:]))
		}
		return
	}
	if !c.ready || c.login != nil && !encrypted || len(c.frames) >= maxQueued {
		return
	}
	frame := make([]byte, 0, 12+len(d)-6)
	frame = append(append(append(frame, to...), from...), d[6:]...)
	c.frames = append(c.frames, frame)
}
