// SPDX-License-Identifier: GPL-2.0-only

//go:build rk3506

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"tinygo_rk3506/aic8800"
)

// peer has just enough of the internet protocols to test the connection.
type peer struct {
	c          *aic8800.Chip
	mac, next  [6]byte // ours and the router's
	ip, router netip.Addr
}

var (
	be        = binary.BigEndian
	zero      = netip.AddrFrom4([4]byte{})
	everyone  = netip.AddrFrom4([4]byte{255, 255, 255, 255})
	broadcast = [6]byte{255, 255, 255, 255, 255, 255}
)

func checksum(b []byte) uint16 {
	var s uint32
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(be.Uint16(b[i:]))
	}
	if len(b)%2 != 0 {
		s += uint32(b[len(b)-1]) << 8
	}
	for s > 0xFFFF {
		s = s>>16 + s&0xFFFF
	}
	return ^uint16(s)
}

func (p *peer) sendIP(to [6]byte, from, dest netip.Addr, protocol byte, data []byte) error {
	f := append(append(append([]byte{}, to[:]...), p.mac[:]...), 8, 0)
	f = append(f, 0x45, 0, 0, 0, 0, 0, 0, 0, 64, protocol, 0, 0)
	f = append(append(f, from.AsSlice()...), dest.AsSlice()...)
	be.PutUint16(f[16:], uint16(20+len(data)))
	be.PutUint16(f[24:], checksum(f[14:34]))
	return p.c.Send(append(f, data...))
}

// receiveIP waits for an IP packet that match accepts.
func (p *peer) receiveIP(d time.Duration, protocol byte, match func(data []byte) bool) (bool, error) {
	for start := time.Now(); time.Since(start) < d; {
		f, err := p.c.Receive(20 * time.Millisecond)
		if err != nil {
			return false, err
		}
		if len(f) < 34 || f[12] != 8 || f[13] != 0 || f[14] != 0x45 || f[23] != protocol {
			if len(f) >= 42 && f[12] == 8 && f[13] == 6 {
				if err := p.arp(f); err != nil {
					return false, err
				}
			}
			continue
		}
		n := int(be.Uint16(f[16:]))
		if n >= 20 && 14+n <= len(f) && checksum(f[14:34]) == 0 && match(f[34:14+n]) {
			return true, nil
		}
	}
	return false, nil
}

// arp answers questions for our address and keeps the router's.
func (p *peer) arp(f []byte) error {
	from, _ := netip.AddrFromSlice(f[28:32])
	about, _ := netip.AddrFromSlice(f[38:42])
	if f[21] == 2 && from == p.router {
		copy(p.next[:], f[22:28])
	}
	if f[21] == 1 && about == p.ip && p.ip.IsValid() {
		var to [6]byte
		copy(to[:], f[22:28])
		return p.sendARP(2, to, from)
	}
	return nil
}

func (p *peer) sendARP(kind byte, to [6]byte, about netip.Addr) error {
	f := append(append(append([]byte{}, to[:]...), p.mac[:]...), 8, 6, 0, 1, 8, 0, 6, 4, 0, kind)
	f = append(append(f, p.mac[:]...), p.ip.AsSlice()...)
	f = append(append(f, to[:]...), about.AsSlice()...)
	return p.c.Send(f)
}

func (p *peer) dhcp(id uint32) error {
	send := func(options ...byte) error {
		m := make([]byte, 8+236, 330)
		be.PutUint16(m, 68)
		be.PutUint16(m[2:], 67)
		b := m[8:]
		b[0], b[1], b[2] = 1, 1, 6
		be.PutUint32(b[4:], id)
		b[10] = 0x80 // answer to everyone, as we have no address yet
		copy(b[28:], p.mac[:])
		m = append(m, 0x63, 0x82, 0x53, 0x63)
		m = append(append(m, options...), 55, 2, 1, 3, 255)
		be.PutUint16(m[4:], uint16(len(m))) // no checksum, which IPv4 allows
		return p.sendIP(broadcast, zero, everyone, 17, m)
	}
	var offered, server [4]byte
	answer := func(want byte) func([]byte) bool {
		return func(d []byte) bool {
			if len(d) < 8+240 || be.Uint16(d[2:]) != 68 || be.Uint32(d[12:]) != id {
				return false
			}
			b, kind := d[8:], byte(0)
			for o := b[240:]; len(o) >= 2 && o[0] != 255; {
				if o[0] == 0 {
					o = o[1:]
					continue
				}
				if 2+int(o[1]) > len(o) {
					break
				}
				v := o[2 : 2+int(o[1])]
				switch {
				case o[0] == 53 && len(v) == 1:
					kind = v[0]
				case o[0] == 54 && len(v) == 4:
					copy(server[:], v)
				case o[0] == 3 && len(v) >= 4:
					p.router, _ = netip.AddrFromSlice(v[:4])
				}
				o = o[2+int(o[1]):]
			}
			copy(offered[:], b[16:20])
			return kind == want
		}
	}
	for try := 0; try < 4; try++ {
		if err := send(53, 1, 1); err != nil {
			return err
		}
		ok, err := p.receiveIP(2*time.Second, 17, answer(2))
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := send(append(append([]byte{53, 1, 3, 50, 4}, offered[:]...), 54, 4, server[0], server[1], server[2], server[3])...); err != nil {
			return err
		}
		if ok, err = p.receiveIP(2*time.Second, 17, answer(5)); err != nil {
			return err
		}
		if ok && p.router.IsValid() {
			p.ip = netip.AddrFrom4(offered)
			return nil
		}
	}
	return errors.New("no address from DHCP")
}

// ping sends n large pings to the router.
func (p *peer) ping(n int) error {
	for try := 0; try < 10 && p.next == [6]byte{}; try++ {
		if err := p.sendARP(1, broadcast, p.router); err != nil {
			return err
		}
		if _, err := p.receiveIP(200*time.Millisecond, 1, func([]byte) bool { return false }); err != nil {
			return err
		}
	}
	if p.next == [6]byte{} {
		return errors.New("the router doesn't answer ARP")
	}
	answers := 0
	var total, longest time.Duration
	for i := 0; i < n; i++ {
		m := make([]byte, 8+1400)
		m[0], m[7] = 8, byte(i)
		for j := range m[8:] {
			m[8+j] = byte(j * (i + 1))
		}
		be.PutUint16(m[2:], checksum(m))
		start := time.Now()
		if err := p.sendIP(p.next, p.ip, p.router, 1, m); err != nil {
			return err
		}
		ok, err := p.receiveIP(500*time.Millisecond, 1, func(d []byte) bool {
			return len(d) == len(m) && d[0] == 0 && d[7] == byte(i) && string(d[8:]) == string(m[8:])
		})
		if err != nil {
			return err
		}
		if ok {
			d := time.Since(start)
			answers, total, longest = answers+1, total+d, max(longest, d)
		}
	}
	if answers == 0 {
		return errors.New("the router doesn't answer pings")
	}
	fmt.Printf("  %d of %d pings with 1400 bytes came back, %d us on average, %d at most\n",
		answers, n, (total / time.Duration(answers)).Microseconds(), longest.Microseconds())
	return nil
}
