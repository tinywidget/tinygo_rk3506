// SPDX-License-Identifier: GPL-2.0-only

package aic8800

import (
	"bytes"
	"crypto/aes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
)

// The login with a password (WPA2-PSK): both sides prove to each other that
// they know it and agree on keys, in four messages. IEEE 802.11, 12.7.

// Bits of a key message's info field.
const (
	keyVersion   = 7 // 2 is HMAC-SHA1 and AES
	keyPairwise  = 1 << 3
	keyInstall   = 1 << 6
	keyAck       = 1 << 7
	keyMIC       = 1 << 8
	keySecure    = 1 << 9
	keyEncrypted = 1 << 12

	keyHead = 99 // bytes before a key message's data
)

var (
	errKeyMessage = errors.New("aic8800: bad key message")
	errDowngrade  = errors.New("aic8800: the access point contradicts its own beacon")

	// ourRSN asks for WPA2 with a password and AES-CCMP.
	ourRSN = []byte("\x30\x14\x01\x00\x00\x0F\xAC\x04\x01\x00\x00\x0F\xAC\x04\x01\x00\x00\x0F\xAC\x02\x00\x00")
)

// passwordKey is PBKDF2 with HMAC-SHA1, 4096 rounds and 32 bytes.
func passwordKey(password, name string) []byte {
	mac := hmac.New(sha1.New, []byte(password))
	var key []byte
	for block := byte(1); block <= 2; block++ {
		mac.Reset()
		mac.Write([]byte(name))
		mac.Write([]byte{0, 0, 0, block})
		u := mac.Sum(nil)
		t := bytes.Clone(u)
		for i := 1; i < 4096; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		key = append(key, t...)
	}
	return key[:32]
}

// expandKey is the standard's PRF.
func expandKey(key []byte, label string, data []byte, size int) []byte {
	var out []byte
	for i := byte(0); len(out) < size; i++ {
		mac := hmac.New(sha1.New, key)
		mac.Write([]byte(label))
		mac.Write([]byte{0})
		mac.Write(data)
		mac.Write([]byte{i})
		out = mac.Sum(out)
	}
	return out[:size]
}

// unwrapKey is AES key unwrapping, RFC 3394.
func unwrapKey(kek, in []byte) ([]byte, error) {
	if len(in) < 24 || len(in)%8 != 0 {
		return nil, errKeyMessage
	}
	c, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	out, n := bytes.Clone(in), len(in)/8-1
	var b [16]byte
	copy(b[:8], in)
	for j := 5; j >= 0; j-- {
		for i := n; i >= 1; i-- {
			binary.BigEndian.PutUint64(b[:], binary.BigEndian.Uint64(b[:])^uint64(n*j+i))
			copy(b[8:], out[i*8:i*8+8])
			c.Decrypt(b[:], b[:])
			copy(out[i*8:], b[8:])
		}
	}
	if string(b[:8]) != "\xA6\xA6\xA6\xA6\xA6\xA6\xA6\xA6" {
		return nil, errKeyMessage
	}
	return out[8:], nil
}

// login is our side of the key exchange with one access point.
type login struct {
	pmk      []byte // from the password
	ap, own  [6]byte
	nonce    []byte // our random number
	apNonce  []byte
	rsn      string // from the beacon
	ptk      []byte // three keys: for checksums, for encrypting keys, for data
	replay   uint64
	verified bool // the access point knows the password: replay counts
	group    []byte
	groupID  byte
	started  bool // the first message came
	done     bool
}

// newKeys are to be given to the chip after sending the reply.
type newKeys struct {
	pairwise, group []byte // nil if they stay as they are
	groupID         byte
}

// handle takes an EAPOL frame and returns the reply, if there is one.
func (l *login) handle(f []byte) (reply []byte, keys newKeys, err error) {
	be := binary.BigEndian
	if len(f) < keyHead || f[1] != 3 || f[4] != 2 {
		return nil, keys, nil // something else
	}
	size := 4 + int(be.Uint16(f[2:]))
	if size < keyHead || size > len(f) || keyHead+int(be.Uint16(f[97:])) > size {
		return nil, keys, errKeyMessage
	}
	f = f[:size]
	info, replay, data := be.Uint16(f[5:]), be.Uint64(f[9:]), f[keyHead:keyHead+int(be.Uint16(f[97:]))]
	if info&keyVersion != 2 || info&keyAck == 0 {
		return nil, keys, errKeyMessage
	}
	if l.verified && replay <= l.replay {
		return nil, keys, nil // an old one
	}

	if info&keyMIC == 0 { // message 1 of 4: the access point's random number
		if info&keyPairwise == 0 || l.done {
			return nil, keys, nil // only believe it before we have keys
		}
		l.started = true
		l.apNonce = bytes.Clone(f[17:49])
		l.ptk = l.pairwiseKeys()
		return l.message(f, 2|keyPairwise|keyMIC, l.nonce, ourRSN), keys, nil
	}

	if l.ptk == nil || !l.valid(f) {
		return nil, keys, errKeyMessage
	}
	if info&keyEncrypted == 0 || info&keySecure == 0 {
		return nil, keys, errKeyMessage
	}
	if data, err = unwrapKey(l.ptk[16:32], data); err != nil {
		return nil, keys, err
	}
	rsn, group, id := keyData(data)
	if group == nil {
		return nil, keys, errKeyMessage
	}
	if info&keyPairwise != 0 { // message 3 of 4
		if info&keyInstall == 0 || !bytes.Equal(f[17:49], l.apNonce) {
			return nil, keys, errKeyMessage
		}
		if string(rsn) != l.rsn {
			return nil, keys, errDowngrade
		}
		reply = l.message(f, 2|keyPairwise|keyMIC|keySecure, nil, nil)
		if !l.done { // installing a key again would start its counter over
			keys.pairwise = l.ptk[32:48]
		}
		l.done = true
	} else { // a new group key
		if !l.done {
			return nil, keys, errKeyMessage
		}
		reply = l.message(f, 2|keyMIC|keySecure, nil, nil)
	}
	l.verified, l.replay = true, replay
	if !bytes.Equal(group, l.group) || id != l.groupID {
		l.group, l.groupID = bytes.Clone(group), id
		keys.group, keys.groupID = l.group, id
	}
	return reply, keys, nil
}

func (l *login) pairwiseKeys() []byte {
	var data []byte
	for _, p := range [][2][]byte{{l.ap[:], l.own[:]}, {l.apNonce, l.nonce}} {
		if bytes.Compare(p[0], p[1]) > 0 {
			p[0], p[1] = p[1], p[0]
		}
		data = append(append(data, p[0]...), p[1]...)
	}
	return expandKey(l.pmk, "Pairwise key expansion", data, 48)
}

func (l *login) sum(f []byte) []byte {
	mac := hmac.New(sha1.New, l.ptk[:16])
	mac.Write(f[:81])
	mac.Write(make([]byte, 16)) // the place of the checksum itself
	mac.Write(f[97:])
	return mac.Sum(nil)[:16]
}

func (l *login) valid(f []byte) bool { return hmac.Equal(l.sum(f), f[81:97]) }

// message makes an answer to the key message f.
func (l *login) message(f []byte, info uint16, nonce, data []byte) []byte {
	be := binary.BigEndian
	m := make([]byte, keyHead, keyHead+len(data))
	m[0], m[1], m[4] = 1, 3, 2
	be.PutUint16(m[2:], uint16(keyHead-4+len(data)))
	be.PutUint16(m[5:], info)
	copy(m[9:17], f[9:17]) // the replay counter
	copy(m[17:49], nonce)
	be.PutUint16(m[97:], uint16(len(data)))
	m = append(m, data...)
	copy(m[81:], l.sum(m))
	return m
}

// keyData finds the access point's RSN element and the group key.
func keyData(d []byte) (rsn, group []byte, id byte) {
	for len(d) >= 2 && 2+int(d[1]) <= len(d) {
		e := d[:2+int(d[1])]
		switch {
		case e[0] == 48 && rsn == nil:
			rsn = e
		case e[0] == 0xDD && len(e) == 8+16 && string(e[2:6]) == "\x00\x0F\xAC\x01":
			group, id = e[8:], e[6]&3
		case e[0] == 0xDD && e[1] == 0:
			return // the rest is filling
		}
		d = d[len(e):]
	}
	return
}
