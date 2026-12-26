// SPDX-License-Identifier: GPL-2.0-only

package aic8800

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"tinygo_rk3506/usb"
)

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func TestKeyFunctions(t *testing.T) {
	// From IEEE 802.11, annex J, and RFC 3394, 4.1.
	if k := passwordKey("password", "IEEE"); !bytes.Equal(k, unhex("f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e")) {
		t.Errorf("password: %x", k)
	}
	if k := expandKey(bytes.Repeat([]byte{0x0B}, 20), "prefix", []byte("Hi There"), 48); !bytes.Equal(k,
		unhex("bcd4c650b30b9684951829e0d75f9d54b862175ed9f00606e17d8da35402ffee75df78c3d31e0f889f012120c0862beb")) {
		t.Errorf("PRF: %x", k)
	}
	kek, plain := unhex("000102030405060708090a0b0c0d0e0f"), unhex("00112233445566778899aabbccddeeff")
	wrapped := unhex("1fa68b0a8112b447aef34bd8fb5a7b829d3e862371d2cfe5")
	if k, err := unwrapKey(kek, wrapped); err != nil || !bytes.Equal(k, plain) {
		t.Errorf("unwrap: %x %v", k, err)
	}
	if !bytes.Equal(wrapKey(kek, plain), wrapped) {
		t.Error("the test's own wrapping is wrong")
	}
	wrapped[5]++
	if _, err := unwrapKey(kek, wrapped); err == nil {
		t.Error("accepts a damaged key")
	}
}

func wrapKey(kek, in []byte) []byte {
	c, _ := aes.NewCipher(kek)
	n := len(in) / 8
	out := append(bytes.Repeat([]byte{0xA6}, 8), in...)
	var b [16]byte
	copy(b[:], out[:8])
	for j := 0; j < 6; j++ {
		for i := 1; i <= n; i++ {
			copy(b[8:], out[i*8:])
			c.Encrypt(b[:], b[:])
			copy(out[i*8:], b[8:])
			binary.BigEndian.PutUint64(b[:], binary.BigEndian.Uint64(b[:])^uint64(n*j+i))
		}
	}
	copy(out, b[:8])
	return out
}

var (
	apAddress  = [6]byte{2, 0, 0, 0, 0, 7}
	ownAddress = [6]byte{2, 0, 0, 1, 2, 3}
)

// accessPoint plays the chip and an access point behind it.
type accessPoint struct {
	t        *testing.T
	login    login // the same calculations, seen from the other side
	rsn      string
	replay   uint64
	groupKey []byte
	out      [][]byte
	log      []string
	keys     map[uint8][]byte // by station
	sent     [][]byte
	open     bool
	status   byte // for joining
	once     bool // only the first time
}

func (a *accessPoint) keyMessage(info uint16, data []byte) {
	be := binary.BigEndian
	a.replay++
	m := make([]byte, keyHead)
	m[0], m[1], m[4] = 2, 3, 2
	be.PutUint16(m[2:], uint16(keyHead-4+len(data)))
	be.PutUint16(m[5:], info)
	m[8] = 16
	be.PutUint64(m[9:], a.replay)
	if info&keyPairwise != 0 {
		copy(m[17:49], a.login.apNonce)
	}
	be.PutUint16(m[97:], uint16(len(data)))
	m = append(m, data...)
	if info&keyMIC != 0 {
		copy(m[81:], a.login.sum(m))
	}
	a.out = append(a.out, air(0, apAddress, "\x88\x8E"+string(m)))
}

func (a *accessPoint) sendGroupKey(info uint16) {
	d := append([]byte(a.rsn), 0xDD, 22, 0, 0x0F, 0xAC, 1, 1, 0)
	d = append(d, a.groupKey...)
	d = append(d, 0xDD)
	for len(d)%8 != 0 {
		d = append(d, 0)
	}
	a.keyMessage(info|2|keyAck|keyMIC|keySecure|keyEncrypted, wrapKey(a.login.ptk[16:32], d))
}

// air makes a record with network data from an access point.
func air(how byte, from [6]byte, d string) []byte {
	f := []byte{0x88, 2, 0, 0}
	if how != 0 {
		f[1] |= 0x40
	}
	f = append(append(append(f, ownAddress[:]...), apAddress[:]...), from[:]...)
	f = append(f, 0, 0, 0, 0)
	if how != 0 {
		f = append(f, make([]byte, 8)...)
	}
	f = append(append(f, snapHead...), d...)
	b := make([]byte, dataHead)
	binary.LittleEndian.PutUint16(b, uint16(len(f)))
	b[36] = how << 2
	return append(b, f...)
}

func (a *accessPoint) Send(e usb.Endpoint, b []byte, _ time.Duration) error {
	le := binary.LittleEndian
	if len(b) == 0 {
		return nil
	}
	if e.Address == 1 {
		d := b[4:]
		if int(le.Uint16(b)) != len(b) || b[2] != 1 || d[24] != 3 || d[25] != 5 || d[23] != 0 {
			a.t.Errorf("sent % x", b)
		}
		frame := append(append([]byte{}, d[8:22]...), d[28:28+le.Uint16(d)]...)
		if v := le.Uint32(d[4:]); v != 0 {
			r := words(1, v&^(1<<31))
			a.out = append(a.out, append([]byte{8, 0, typeSent, 0}, r...))
		}
		if frame[12] == 0x88 && frame[13] == 0x8E {
			a.key(frame[14:])
		} else {
			a.sent = append(a.sent, frame)
		}
		return nil
	}
	id, p := le.Uint16(b[8:]), b[16:]
	answer := []byte{0, 0}
	switch id {
	case scanStart:
		a.out = append(a.out, message(scanStarted, nil), message(scanResult, result(7, -50, a.rsn != "", "\x00\x04home"+a.rsn)),
			message(scanDone, []byte{3, 0, 1}))
		return nil
	case smConnect:
		if len(p) != 320 || string(p[:5]) != "\x04home" || p[39] != 7 || le.Uint16(p[40:]) != 2437 || p[61] != 3 {
			a.t.Errorf("connect: % x", p)
		}
		a.out = append(a.out, message(id+1, answer))
		ind := make([]byte, 900)
		ind[0], ind[10], ind[12] = a.status, 5, 1
		if a.rsn != "" && a.status == 0 {
			a.keyMessage(2|keyPairwise|keyAck, nil) // can overtake the indication
		}
		a.out = append(a.out, message(smConnected, ind))
		if a.once {
			a.status = 0
		}
		return nil
	case macAddKey:
		a.log = append(a.log, "key")
		if p[4] != 16 || p[40] != cipherCCMP || p[41] != 3 || p[43] == 1 != (p[1] == 5) || p[1] == noStation && p[0] != 1 {
			a.t.Errorf("key: % x", p)
		}
		a.keys[p[1]] = bytes.Clone(p[8:24])
	case mePort:
		a.log = append(a.log, "open")
		a.open = p[0] == 5 && p[1] == 1
	case smDisconnect:
		a.log = append(a.log, "leave")
	}
	a.out = append(a.out, message(id+1, answer))
	return nil
}

func (a *accessPoint) key(m []byte) {
	info := binary.BigEndian.Uint16(m[5:])
	if info&keySecure == 0 { // message 2
		a.login.nonce = bytes.Clone(m[17:49])
		a.login.ptk = a.login.pairwiseKeys()
		if !a.login.valid(m) {
			a.log = append(a.log, "wrong password")
			a.out = append(a.out, message(smDisconnected, []byte{15, 0, 3, 0, 0}))
			return
		}
		if !bytes.Equal(m[keyHead:], ourRSN) {
			a.t.Errorf("message 2: % x", m)
		}
		a.sendGroupKey(keyPairwise | keyInstall)
		return
	}
	if !a.login.valid(m) {
		a.t.Error("bad checksum")
	}
	a.log = append(a.log, "answer")
}

func (a *accessPoint) Receive(_ usb.Endpoint, b []byte, _ time.Duration) (int, error) {
	if len(a.out) == 0 {
		return 0, usb.ErrTimeout
	}
	n := copy(b, a.out[0])
	a.out = a.out[1:]
	return n, nil
}

func newAccessPoint(t *testing.T, password, rsn string) (*accessPoint, *Chip) {
	random = func(b []byte) error {
		for i := range b {
			b[i] = byte(i)
		}
		return nil
	}
	a := &accessPoint{t: t, rsn: rsn, groupKey: bytes.Repeat([]byte{9}, 16), keys: map[uint8][]byte{},
		login: login{pmk: passwordKey(password, "home"), ap: apAddress, own: ownAddress, apNonce: bytes.Repeat([]byte{5}, 32)}}
	return a, &Chip{link: a, station: 3, address: ownAddress, buf: make([]byte, 4096),
		out: usb.Endpoint{Address: 2, MaxPacket: 512}, data: usb.Endpoint{Address: 1, MaxPacket: 512},
		in: []usb.Endpoint{{Address: 0x81}, {Address: 0x82}}}
}

func TestConnect(t *testing.T) {
	a, c := newAccessPoint(t, "correct horse", psk)
	n, err := c.Connect("home", "correct horse")
	if err != nil || n.BSSID != apAddress {
		t.Fatal(n, err)
	}
	if want := []string{"answer", "key", "key", "open"}; !a.open || len(a.log) != 4 || a.log[0] != want[0] || a.log[3] != want[3] {
		t.Error(a.log)
	}
	if !bytes.Equal(a.keys[5], a.login.ptk[32:]) || !bytes.Equal(a.keys[noStation], a.groupKey) {
		t.Errorf("%x", a.keys)
	}

	// The same message again must be answered, but not give the same key again.
	a.log = nil
	a.sendGroupKey(keyPairwise | keyInstall)
	// Then a new group key, and the same message once more, as an attacker may send it.
	a.groupKey = bytes.Repeat([]byte{8}, 16)
	a.sendGroupKey(0)
	a.out = append(a.out, a.out[len(a.out)-1])
	// An IP frame as it should be, one that isn't encrypted, and two in one.
	a.out = append(a.out, air(3, apAddress, "\x08\x00hello"), air(0, apAddress, "\x08\x00evil"))
	two := air(3, apAddress, "")
	two = two[:len(two)-6]
	two[dataHead+24] |= 0x80
	for _, s := range []string{"one", "two."} {
		two = append(append(append(two, ownAddress[:]...), apAddress[:]...), 0, byte(8+len(s)))
		two = append(append(two, snapHead+"\x08\x00"...), s...)
		for (len(two)-dataHead-34)%4 != 0 {
			two = append(two, 0)
		}
	}
	binary.LittleEndian.PutUint16(two, uint16(len(two)-dataHead))
	a.out = append(a.out, two)
	for _, want := range []string{"hello", "one", "two."} {
		f, err := c.Receive(time.Second)
		if want = string(ownAddress[:]) + string(apAddress[:]) + "\x08\x00" + want; err != nil || string(f) != want {
			t.Errorf("% x, want % x, %v", f, want, err)
		}
	}
	if f, err := c.Receive(20 * time.Millisecond); f != nil || err != nil {
		t.Error(f, err)
	}
	if len(a.log) != 3 || a.log[0] != "answer" || a.log[1] != "answer" || a.log[2] != "key" || a.keys[noStation][0] != 8 {
		t.Error(a.log, a.keys)
	}

	for _, size := range []int{14, 60, 494, 1514} { // 494 makes a full packet
		if err := c.Send(make([]byte, size)); err != nil || len(a.sent[len(a.sent)-1]) != size {
			t.Error(size, err)
		}
	}
	if err := c.Send(make([]byte, 1515)); err == nil {
		t.Error("sent too much")
	}
	a.out = append(a.out, message(smDisconnected, []byte{2, 0, 3, 0, 0}))
	if _, err := c.Receive(time.Second); err != ErrDisconnected || c.Send(make([]byte, 60)) != ErrDisconnected {
		t.Error(err)
	}
}

func TestConnectFails(t *testing.T) {
	for _, x := range []struct {
		name, password, rsn string
		want                error
	}{
		{"home", "wrong password", psk, ErrPassword},
		{"home", "short", psk, ErrPassword},
		{"home", "", psk, ErrUnsupported},
		{"home", "correct horse", "", ErrUnsupported}, // it should be protected
		{"home", "correct horse", sae, ErrUnsupported},
		{"home", "correct horse", office, ErrUnsupported},
		{"other", "correct horse", psk, ErrNoNetwork},
		{"home", "", "", nil},
		{"home", "correct horse", both, nil},
	} {
		a, c := newAccessPoint(t, "correct horse", x.rsn)
		if _, err := c.Connect(x.name, x.password); err != x.want {
			t.Errorf("%+v: %v", x, err)
		}
		if x.want != nil && (len(a.keys) > 0 || c.ready) {
			t.Error("connected all the same")
		}
	}
	a, c := newAccessPoint(t, "correct horse", psk)
	a.status = 17
	refused := (*RefusedError)(nil)
	if _, err := c.Connect("home", "correct horse"); !errors.As(err, &refused) || refused.Code != 17 {
		t.Error(err)
	}
	a, c = newAccessPoint(t, "correct horse", psk)
	a.status, a.once = 1, true
	if _, err := c.Connect("home", "correct horse"); err != nil || !c.ready {
		t.Error("no second try:", err)
	}
	// Message 3 names other ways to log in than the beacon did.
	a, c = newAccessPoint(t, "correct horse", both)
	a.rsn = both
	c.event = nil
	n := Network{Name: "home", BSSID: apAddress, Channel: 6, Security: WPA2, rsn: psk}
	if err := c.join(n, "correct horse"); err != errDowngrade {
		t.Error(err)
	}
}

func TestDamagedInput(t *testing.T) {
	_, c := newAccessPoint(t, "x", psk)
	c.ap, c.ready = apAddress, true
	whole := air(3, apAddress, "\x08\x00hello")
	whole[dataHead+24] |= 0x80
	for n := range whole {
		c.parseData(whole[:n])
	}
	l := login{pmk: make([]byte, 32), nonce: make([]byte, 32)}
	m := make([]byte, 150)
	m[1], m[4], m[3], m[98] = 3, 2, 146, 51
	for _, info := range []uint16{0x8A, 0x13CA, 0x1382} {
		binary.BigEndian.PutUint16(m[5:], info)
		for n := range m {
			l.handle(m[:n])
		}
		l.handle(m)
	}
}
