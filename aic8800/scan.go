// SPDX-License-Identifier: GPL-2.0-only

package aic8800

import (
	"encoding/binary"
	"errors"
	"sort"
	"time"
)

const (
	taskScan = 4
	taskME   = 5 // connecting and other management

	scanStart    = taskScan<<10 + 0
	scanDone     = taskScan<<10 + 1
	scanResult   = taskScan<<10 + 4
	scanStarted  = taskScan<<10 + 9
	meConfigure  = taskME<<10 + 0
	meChannels   = taskME<<10 + 2
	maxPower     = 20 // dBm
	listenOnly   = 1  // a flag of a channel
	channelCount = 13
)

var (
	errRefused = errors.New("aic8800: the chip refused")
	errScan    = errors.New("aic8800: the scan didn't end")
)

// Security is what a network asks for.
type Security uint8

const (
	NoSecurity Security = iota
	WEP
	WPA        // the first version only
	WPA2       // with a password
	WPA3       // with a password, and not with WPA2
	WPA2WPA3   // with a password, either
	Enterprise // with accounts
	OtherSecurity
)

func (s Security) String() string {
	return [...]string{"open", "WEP", "WPA", "WPA2", "WPA3", "WPA2/WPA3", "enterprise", "other"}[s]
}

// Network is an access point that Scan found.
type Network struct {
	Name     string // empty if it's hidden
	BSSID    [6]byte
	Channel  int
	Signal   int // in dBm: -40 is strong, -90 hardly usable
	Security Security

	rsn string // the element in which it says how to log in
}

// channel appends the description of a 2.4 GHz channel. Not all countries
// allow 12 and 13, so we only listen there.
func channel(b []byte, n int) []byte {
	flags := byte(0)
	if n > 11 {
		flags = listenOnly
	}
	b = binary.LittleEndian.AppendUint16(b, uint16(2407+5*n))
	return append(b, 0, flags, maxPower, 0)
}

// configure says what we can do: 802.11n with one antenna on 20 MHz. The chip
// could also do 40 MHz and 802.11ax.
func (c *Chip) configure() error {
	le := binary.LittleEndian
	m := make([]byte, 112)
	le.PutUint16(m, 0x012D) // LDPC, no MIMO power save, short guard interval, STBC
	m[2] = 3 | 7<<2         // 64 KB at once, 16 us between frames
	m[3] = 0xFF             // rates MCS 0 to 7
	le.PutUint16(m[13:], 72)
	m[15] = 1
	le.PutUint16(m[100:], 1000) // how long it tries to send something, in ms
	m[103] = 1                  // 802.11n; 802.11ac and ax, power save and others stay off
	if _, err := c.request(taskME, meConfigure, m); err != nil {
		return err
	}
	m = make([]byte, 0, 254)
	for n := 1; n <= channelCount; n++ {
		m = channel(m, n)
	}
	m = m[:254] // the rest is for 5 GHz, up to the counts
	m[252] = channelCount
	_, err := c.request(taskME, meChannels, m)
	return err
}

func (c *Chip) startNetwork(address [6]byte) error {
	le := binary.LittleEndian
	m := make([]byte, 72)
	if c.phy>>16&0xF == 2 { // which radio it has; no corrections
		for i := 0; i < 8; i++ {
			le.PutUint32(m[i*4:], 0x0100_0000)
		}
		m[32] = 2
	} else {
		m[0] = 2
	}
	le.PutUint32(m[64:], 300) // ms, for a kind of power save
	le.PutUint16(m[68:], 20)  // how exact its slow clock is, in ppm
	if _, err := c.request(taskMAC, macStart, m); err != nil {
		return err
	}
	if err := c.writeMask(0x4033_B300, 0xFF, 0x0E); err != nil { // receiver gain
		return err
	}
	// Share the antenna with Bluetooth.
	m = make([]byte, 16)
	m[0], m[2] = 1, 1
	if _, err := c.request(taskMAC, macCoexist, m); err != nil {
		return err
	}
	m = make([]byte, 10)
	copy(m[2:], address[:])
	a, err := c.request(taskMAC, macAddStation, m)
	if err != nil {
		return err
	}
	if len(a) < 2 {
		return errFormat
	}
	if a[0] != 0 {
		return errRefused
	}
	c.station, c.address = a[1], address
	return nil
}

// Scan looks for networks, the strongest first. It needs Start.
func (c *Chip) Scan() ([]Network, error) {
	m := make([]byte, 0, 376)
	for n := 1; n <= channelCount; n++ {
		m = channel(m, n)
	}
	m = m[:376]
	// At 252 are the names to look for: one, which is empty and means all.
	copy(m[352:], "\xFF\xFF\xFF\xFF\xFF\xFF") // any access point
	m[366] = c.station
	m[367] = channelCount
	m[368] = 1

	var found []Network
	done, status := false, byte(0)
	c.event = func(id uint16, p []byte) {
		switch id {
		case scanResult:
			if n, ok := parseResult(p); ok {
				found = addNetwork(found, n)
			}
		case scanDone:
			done = true
			if len(p) > 1 {
				status = p[1]
			}
		}
	}
	defer func() { c.event = nil }()
	if _, err := c.command(taskScan, scanStart, m, scanStarted); err != nil {
		return nil, err
	}
	for start := time.Now(); !done; {
		if time.Since(start) > 10*time.Second {
			return found, errScan
		}
		if err := c.receive(c.message); err != nil {
			return found, err
		}
		time.Sleep(time.Millisecond)
	}
	if status != 0 {
		return found, errRefused
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Signal > found[j].Signal })
	return found, nil
}

// addNetwork adds n, or updates the entry of the same access point.
func addNetwork(all []Network, n Network) []Network {
	for i := range all {
		if a := &all[i]; a.BSSID == n.BSSID {
			if n.Name == "" {
				n.Name = a.Name
			}
			n.Signal = max(n.Signal, a.Signal)
			*a = n
			return all
		}
	}
	return append(all, n)
}

// parseResult reads a scan result: 12 bytes from the chip, then the beacon or
// probe response as it came over the air.
func parseResult(p []byte) (Network, bool) {
	const fixed = 24 + 12 // the header, then time, interval and capabilities
	le := binary.LittleEndian
	if len(p) < 12+fixed {
		return Network{}, false
	}
	size, freq, signal := int(le.Uint16(p)), int(le.Uint16(p[4:])), int(int8(p[9]))
	frame := p[12:]
	if size < fixed || size > len(frame) {
		return Network{}, false
	}
	frame = frame[:size]
	if t := frame[0]; t != 0x80 && t != 0x50 {
		return Network{}, false
	}
	n := Network{Channel: (freq - 2407) / 5, Signal: signal}
	copy(n.BSSID[:], frame[16:])
	if frame[34]&0x10 != 0 { // encrypted; without more, that's WEP
		n.Security = WEP
	}
	for e := frame[fixed:]; len(e) >= 2 && 2+int(e[1]) <= len(e); e = e[2+int(e[1]):] {
		v := e[2 : 2+int(e[1])]
		switch {
		case e[0] == 0 && len(v) <= 32:
			for _, b := range v {
				if b != 0 { // some hide the name by sending zeros
					n.Name = string(v)
					break
				}
			}
		case e[0] == 3 && len(v) == 1: // a neighbour can be heard on the wrong channel
			n.Channel = int(v[0])
		case e[0] == 48:
			n.Security, n.rsn = parseRSN(v).security(), string(e[:2+len(v)])
		case e[0] == 221 && len(v) >= 4 && string(v[:4]) == "\x00\x50\xF2\x01" && n.Security == WEP:
			n.Security = WPA
		}
	}
	return n, true
}

// rsn is what a network's element about logging in says.
type rsn struct {
	group              byte // the cipher for broadcasts, 4 is AES-CCMP
	ccmp               bool // offers AES-CCMP for the rest
	psk, sae, accounts bool
	plainPSK           bool // psk without extras
	needsPMF           bool // wants protected management frames
}

func parseRSN(v []byte) (r rsn) {
	// Version, group cipher, a list of ciphers, a list of login methods, flags.
	const ours = "\x00\x0F\xAC"
	next := func() (list []byte) {
		if len(v) < 2 {
			return nil
		}
		n := int(binary.LittleEndian.Uint16(v)) * 4
		if n > len(v)-2 {
			v = nil
			return nil
		}
		list, v = v[2:2+n], v[2+n:]
		return list
	}
	if len(v) < 6 {
		return r
	}
	if string(v[2:5]) == ours {
		r.group = v[5]
	}
	v = v[6:]
	for l := next(); len(l) >= 4; l = l[4:] {
		r.ccmp = r.ccmp || string(l[:4]) == ours+"\x04"
	}
	for l := next(); len(l) >= 4; l = l[4:] {
		if string(l[:3]) != ours {
			continue
		}
		switch l[3] {
		case 2:
			r.psk, r.plainPSK = true, true
		case 4, 6:
			r.psk = true
		case 8, 9, 24, 25:
			r.sae = true
		case 1, 3, 5, 11, 12, 13:
			r.accounts = true
		}
	}
	r.needsPMF = len(v) >= 2 && v[0]&0x40 != 0
	return r
}

func (r rsn) security() Security {
	switch {
	case r.psk && r.sae:
		return WPA2WPA3
	case r.psk:
		return WPA2
	case r.sae:
		return WPA3
	case r.accounts:
		return Enterprise
	}
	return OtherSecurity
}
