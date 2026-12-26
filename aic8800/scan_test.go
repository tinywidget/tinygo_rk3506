// SPDX-License-Identifier: GPL-2.0-only

package aic8800

import (
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
	"time"

	"tinygo_rk3506/usb"
)

// result makes the parameters of a scan result.
func result(id byte, signal int8, encrypted bool, elements string) []byte {
	frame := make([]byte, 36)
	frame[0] = 0x80
	copy(frame[16:], []byte{2, 0, 0, 0, 0, id})
	if encrypted {
		frame[34] = 0x11
	}
	frame = append(frame, elements...)
	p := binary.LittleEndian.AppendUint16(nil, uint16(len(frame)))
	p = append(p, 0x80, 0, 0x85, 0x09, 0, 0xFF, 0xFF, byte(signal), 0, 0) // 2437 MHz
	return append(p, frame...)
}

func message(id uint16, param []byte) []byte {
	le := binary.LittleEndian
	b := le.AppendUint16(nil, uint16(12+len(param)))
	b = append(b, 0x11, 0)
	b = le.AppendUint16(b, id)
	b = append(b, 100, 0, 4, 0)
	b = le.AppendUint16(b, uint16(len(param)))
	b = append(b, 0, 0, 0, 0)
	b = append(b, param...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

const (
	rsnHead = "\x01\x00\x00\x0F\xAC\x04\x01\x00\x00\x0F\xAC\x04"
	psk     = "\x30\x14" + rsnHead + "\x01\x00\x00\x0F\xAC\x02\x00\x00"
	both    = "\x30\x18" + rsnHead + "\x02\x00\x00\x0F\xAC\x02\x00\x0F\xAC\x08\x00\x00"
	sae     = "\x30\x14" + rsnHead + "\x01\x00\x00\x0F\xAC\x08\x00\x00"
	office  = "\x30\x14" + rsnHead + "\x01\x00\x00\x0F\xAC\x01\x00\x00"
	wpa     = "\xDD\x04\x00\x50\xF2\x01"
)

func same(a, b Network) bool {
	a.rsn, b.rsn = "", ""
	return a == b
}

func TestParseResult(t *testing.T) {
	for _, x := range []struct {
		elements  string
		encrypted bool
		want      Network
	}{
		{"\x00\x04home\x03\x01\x07", false, Network{Name: "home", Channel: 7}},
		{"\x00\x04home", true, Network{Name: "home", Channel: 6, Security: WEP}},
		{"\x00\x02\x00\x00" + psk, true, Network{Channel: 6, Security: WPA2}},
		{wpa, true, Network{Channel: 6, Security: WPA}},
		{psk + wpa, true, Network{Channel: 6, Security: WPA2}},
		{wpa + psk, true, Network{Channel: 6, Security: WPA2}},
		{both, true, Network{Channel: 6, Security: WPA2WPA3}},
		{sae, true, Network{Channel: 6, Security: WPA3}},
		{office, true, Network{Channel: 6, Security: Enterprise}},
		{"\x30\x02\x01\x00", true, Network{Channel: 6, Security: OtherSecurity}},
		{"\x30\x08\x01\x00\x00\x0F\xAC\x04\xFF\xFF", true, Network{Channel: 6, Security: OtherSecurity}},
		{"\x00\x04home\x03\xFFx", false, Network{Name: "home", Channel: 6}}, // cut off
	} {
		x.want.BSSID, x.want.Signal = [6]byte{2, 0, 0, 0, 0, 9}, -60
		if got, ok := parseResult(result(9, -60, x.encrypted, x.elements)); !ok || !same(got, x.want) {
			t.Errorf("%q: %+v", x.elements, got)
		}
	}
	whole := result(1, -60, false, "")
	for n := range whole {
		if _, ok := parseResult(whole[:n]); ok {
			t.Errorf("accepts %d bytes", n)
		}
	}
}

// scanChip answers a scan in pieces.
type scanChip struct {
	sent   []byte
	pieces [][]byte // what each Receive returns; nil for a timeout
}

func (s *scanChip) Send(_ usb.Endpoint, b []byte, _ time.Duration) error {
	s.sent = append([]byte{}, b...)
	return nil
}

func (s *scanChip) Receive(_ usb.Endpoint, b []byte, _ time.Duration) (int, error) {
	if len(s.pieces) == 0 {
		return 0, usb.ErrTimeout
	}
	p := s.pieces[0]
	s.pieces = s.pieces[1:]
	n := copy(b, p)
	if n == 0 || n%512 == 0 { // it ends with a short packet
		return n, usb.ErrTimeout
	}
	return n, nil
}

func TestScan(t *testing.T) {
	long := message(scanResult, result(3, -50, false, "\x00\x04long"+strings.Repeat("\xDD\xC8"+strings.Repeat("x", 200), 3)))
	first := append(message(scanResult, result(1, -80, false, "\x00\x01a")), message(scanStarted, nil)...)
	s := &scanChip{pieces: [][]byte{
		first, // a result before the confirmation, in one transfer
		nil,
		long[:512], long[512:],
		append(message(scanResult, result(2, -40, true, psk)), message(scanResult, result(1, -70, false, "\x00\x00"))...),
		message(scanDone, []byte{3, 0, 3}),
	}}
	c := &Chip{link: s, station: 3, buf: make([]byte, 4096), out: usb.Endpoint{MaxPacket: 512}, in: []usb.Endpoint{{}}}
	got, err := c.Scan()
	if err != nil {
		t.Fatal(err)
	}
	want := []Network{
		{"", [6]byte{2, 0, 0, 0, 0, 2}, 6, -40, WPA2, psk},
		{"long", [6]byte{2, 0, 0, 0, 0, 3}, 6, -50, NoSecurity, ""},
		{"a", [6]byte{2, 0, 0, 0, 0, 1}, 6, -70, NoSecurity, ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	p := s.sent[16:]
	if len(p) != 376 || p[0] != 0x6C || p[1] != 9 || p[3] != 0 || p[11*6+3] != listenOnly || p[352] != 0xFF || p[366] != 3 || p[367] != 13 {
		t.Errorf("sent % x", p)
	}

	s.pieces = [][]byte{message(scanStarted, nil), message(scanDone, []byte{3, 1, 0})}
	if _, err := c.Scan(); err != errRefused {
		t.Error(err)
	}
}
