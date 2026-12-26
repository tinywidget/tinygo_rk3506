package aic8800

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"tinygo_rk3506/usb"
)

// memoryChip has memory and does the commands that Start uses.
type memoryChip struct {
	t       *testing.T
	mem     map[uint32]uint32
	answer  []byte
	started []uint32 // programs, in order
	mac     []uint16 // other messages, in order
	refuse  byte     // the status for adding a station
	broken  uint32   // an address that doesn't keep what is written
}

func (m *memoryChip) Send(_ usb.Endpoint, b []byte, _ time.Duration) error {
	le := binary.LittleEndian
	if int(le.Uint16(b)) != len(b)-4 || int(le.Uint16(b[14:])) != len(b)-16 {
		m.t.Errorf("wrong lengths in % x", b[:16])
	}
	id, p := le.Uint16(b[8:]), b[16:]
	word := func(i int) uint32 { return le.Uint32(p[i*4:]) }
	var out []byte
	switch id {
	case memRead:
		out = words(word(0), m.mem[word(0)])
	case memWrite:
		m.mem[word(0)] = word(1)
		out = words(word(0), word(1))
	case memWriteMask:
		m.mem[word(0)] = m.mem[word(0)]&^word(1) | word(2)
		out = words(word(0), 0)
	case memWriteMany:
		if len(p) != 520 || word(1) > 512 {
			m.t.Errorf("block of %d bytes in a message of %d", word(1), len(p))
		}
		for i := uint32(0); i < word(1); i += 4 {
			if a := word(0) + i; a != m.broken {
				m.mem[a] = word(2 + int(i/4))
			}
		}
		out = words(0)
	case startProgram:
		m.started = append(m.started, word(0), word(1))
		if word(1) == 4 {
			m.mem[0x5000+4] = 0x8000_0001
		}
		out = words(0)
	default:
		m.mac = append(m.mac, id)
		switch id {
		case macFWVersion:
			out = append([]byte{4}, "v1.0....."...)
		case macGetAddress:
			out = []byte{2, 0, 0, 1, 2, 3}
		case macVersion:
			out = words(0x0604_0301, 0, 0, 0, 0, 0xB011_FA5F, 0)
		case macAddStation:
			if string(p) != "\x00\x00\x02\x00\x00\x01\x02\x03\x00\x00" {
				m.t.Errorf("station % x", p)
			}
			out = []byte{m.refuse, 3}
		}
	}
	m.answer = le.AppendUint16(nil, uint16(12+len(out)))
	m.answer = append(m.answer, 0x11, 0)
	m.answer = le.AppendUint16(m.answer, id+1)
	m.answer = append(m.answer, 100, 0, 0, 0)
	m.answer = le.AppendUint16(m.answer, uint16(len(out)))
	m.answer = append(m.answer, 0, 0, 0, 0)
	m.answer = append(m.answer, out...)
	return nil
}

func (m *memoryChip) Receive(_ usb.Endpoint, b []byte, _ time.Duration) (int, error) {
	if m.answer == nil {
		return 0, usb.ErrTimeout
	}
	n := copy(b, m.answer)
	m.answer = nil
	return n, nil
}

func newMemoryChip(t *testing.T) (*memoryChip, *Chip) {
	m := &memoryChip{t: t, mem: map[uint32]uint32{
		0x4050_0000: 0x0F07_8818, 0x20: 0x8818_0001,
		addrPointers: 0x1000, addrPointers + 8: 0x2000, addrPointers + 12: 0x3000,
		addrPointers + 16: 0x4000, addrPointers + 20: 0x5000}}
	return m, &Chip{link: m, buf: make([]byte, 4096), out: usb.Endpoint{Address: 2, Type: usb.Bulk, MaxPacket: 512},
		in: []usb.Endpoint{{Address: 0x82, MaxPacket: 512}}}
}

func testFirmware() Firmware {
	file := func(n int, seed uint32) []byte {
		b := make([]byte, 0, n)
		for i := 0; i < n; i += 4 {
			b = binary.LittleEndian.AppendUint32(b, seed+uint32(i))
		}
		return b
	}
	table := file(144, 7)
	copy(table, words(0x0018_7F00))
	copy(table[128:], words(0x0011_0888, 0x0018_1235, 0x0011_08EC, 0x0018_4E09))
	return Firmware{Patch: file(1300, 100), PatchTable: table, Calibration: file(516, 9000)}
}

func TestStart(t *testing.T) {
	m, c := newMemoryChip(t)
	fw := testFirmware()
	info, err := c.Start(fw)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Info{[6]byte{2, 0, 0, 1, 2, 3}, "v1.0", 0x0604_0301, 0xB011_FA5F}); info != want {
		t.Errorf("%+v", info)
	}
	for _, f := range []struct {
		addr uint32
		data []byte
	}{{addrPatch, fw.Patch}, {addrCalibration, fw.Calibration}, {0x0018_7F00, fw.PatchTable[:128]},
		{0x2000, words(ldpcTable[:]...)}, {0x3000, words(agcTable[:]...)}, {0x4000, words(txGainMap[:]...)}} {
		for i := 0; i < len(f.data); i += 4 {
			if got := m.mem[f.addr+uint32(i)]; got != binary.LittleEndian.Uint32(f.data[i:]) {
				t.Fatalf("%#x is %#x", f.addr+uint32(i), got)
			}
		}
	}
	for a, want := range map[uint32]uint32{0x0011_0888: 0x0018_1235, 0x0011_08EC: 0x0018_4E09, 0x1090: 0x0013_FC00,
		0x4050_0010: 6, 0x7000_1000: 0x0010_8101, 0x4010_300C: 1} {
		if m.mem[a] != want {
			t.Errorf("%#x is %#x, want %#x", a, m.mem[a], want)
		}
	}
	if c.station != 3 {
		t.Error("station", c.station)
	}
	if len(m.started) != 4 || m.started[0] != 0x0013_0009 || m.started[2] != addrFirmware || m.started[3] != 5 {
		t.Errorf("started %#x", m.started)
	}
	want := []uint16{123, 128, 119, 103, 103, 103, 103, 105, 115, 0, 4,
		meConfigure, meChannels, 2, 101, 6}
	if len(m.mac) != len(want) {
		t.Fatal(m.mac)
	}
	for i := range want {
		if m.mac[i] != want[i] {
			t.Fatal(m.mac)
		}
	}
}

func TestStartFails(t *testing.T) {
	m, c := newMemoryChip(t)
	m.broken = addrPatch + 512
	if _, err := c.Start(testFirmware()); !errors.Is(err, errVerify) {
		t.Error(err)
	}
	m, c = newMemoryChip(t)
	m.mem[0x20] = 2 // another ROM: nothing may be written
	m.mem[0x4050_0010] = 1234
	if _, err := c.Start(testFirmware()); !errors.Is(err, errVersion) || m.mem[0x4050_0010] != 1234 {
		t.Error(err)
	}
	m, c = newMemoryChip(t)
	m.refuse = 1
	if _, err := c.Start(testFirmware()); !errors.Is(err, errRefused) {
		t.Error(err)
	}
	_, c = newMemoryChip(t)
	if _, err := c.Start(Firmware{}); !errors.Is(err, errFirmware) {
		t.Error(err)
	}
}
