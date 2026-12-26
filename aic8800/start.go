// SPDX-License-Identifier: GPL-2.0-only

package aic8800

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// The steps, their order, the addresses and the values here are those of
// AICSemi's Linux driver, for an AIC8800DC with ROM 1 and no flash.

// More message numbers. Each request's confirmation has the next number.
const (
	taskMAC = 0

	memWrite     = taskDebug<<10 + 2
	memWriteMany = taskDebug<<10 + 11
	startProgram = taskDebug<<10 + 13
	memWriteMask = taskDebug<<10 + 17

	macReset      = 0
	macStart      = 2
	macVersion    = 4
	macAddStation = 6
	macCoexist    = 101
	macRFConfig   = 103
	macRFCalib    = 105
	macGetAddress = 115
	macTxPower    = 119
	macStackStart = 123
	macFWVersion  = 128
)

// Addresses in the chip's memory.
const (
	addrPatch       = 0x0018_0000
	addrCalibration = 0x0013_0000
	addrFirmware    = 0x0015_0000 // where it says that it starts; it's in ROM
	addrPointers    = 0x0001_0164 // table of where the firmware keeps settings
)

// Firmware is what the chip needs from outside, see package firmware.
type Firmware struct {
	Patch, PatchTable, Calibration []byte
}

// Info is what the chip says about itself once its firmware runs.
type Info struct {
	Address  [6]byte // the MAC address, zero if it has none
	Firmware string
	Version  uint32
	Features uint32
}

// StepError tells how far Start came.
type StepError struct {
	Step string
	Err  error
}

func (e *StepError) Error() string { return "aic8800: " + e.Step + ": " + e.Err.Error() }
func (e *StepError) Unwrap() error { return e.Err }

var (
	errVersion  = errors.New("not the version of the chip that this is made for")
	errVerify   = errors.New("the chip's memory doesn't hold what was written")
	errFirmware = errors.New("bad firmware file")
	errCalib    = errors.New("the calibration program left no result")
)

// Start loads the firmware, starts it, calibrates the radio and gets the
// chip ready for Scan. The chip has to be fresh from Open.
func (c *Chip) Start(fw Firmware) (Info, error) {
	var info Info
	for _, s := range []struct {
		name string
		do   func() error
	}{
		{"setting up the USB side", c.setUpUSB},
		{"setting up clocks and power", c.setUpSystem},
		{"loading the patch", func() error { return c.upload(addrPatch, fw.Patch) }},
		{"loading the settings", c.loadSettings},
		{"applying the patch", func() error { return c.applyPatch(fw.PatchTable) }},
		{"running the calibration program", func() error { return c.runCalibration(fw.Calibration) }},
		{"starting the firmware", c.startFirmware},
		{"starting the network stack", func() error {
			_, err := c.request(taskMAC, macStackStart, []byte{1, 0, 0, 0})
			return err
		}},
		{"reading the firmware's name", func() error {
			a, err := c.request(taskMAC, macFWVersion, []byte{0})
			if err == nil && len(a) > 1 {
				info.Firmware = string(bytes.TrimRight(a[1:min(1+int(a[0]), len(a))], "\x00"))
			}
			return err
		}},
		{"setting the transmit power", c.setTxPower},
		{"setting the gain", c.setGain},
		{"calibrating the radio", c.calibrateRadio},
		{"reading the MAC address", func() error {
			a, err := c.request(taskMAC, macGetAddress, []byte{1, 0, 0, 0})
			if err == nil && len(a) < 6 {
				err = errFormat
			}
			copy(info.Address[:], a)
			return err
		}},
		{"resetting the MAC", func() error {
			_, err := c.request(taskMAC, macReset, nil)
			return err
		}},
		{"reading the version", func() error {
			a, err := c.request(taskMAC, macVersion, nil)
			if err == nil && len(a) < 24 {
				err = errFormat
			}
			if err == nil {
				info.Version = binary.LittleEndian.Uint32(a)
				c.phy = binary.LittleEndian.Uint32(a[12:])
				info.Features = binary.LittleEndian.Uint32(a[20:])
			}
			return err
		}},
		{"setting what the network can do", c.configure},
		{"starting the network", func() error { return c.startNetwork(info.Address) }},
	} {
		if c.Trace != nil {
			c.Trace(s.name)
		}
		if err := s.do(); err != nil {
			return info, &StepError{s.name, err}
		}
	}
	return info, nil
}

func (c *Chip) request(task, id uint16, param []byte) ([]byte, error) {
	return c.command(task, id, param, id+1)
}

func words(v ...uint32) []byte {
	b := make([]byte, 0, len(v)*4)
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, x)
	}
	return b
}

func (c *Chip) write(addr, v uint32) error {
	_, err := c.request(taskDebug, memWrite, words(addr, v))
	return err
}

// writeMask changes the bits in mask to those in v.
func (c *Chip) writeMask(addr, mask, v uint32) error {
	_, err := c.request(taskDebug, memWriteMask, words(addr, mask, v))
	return err
}

// upload writes data and reads some of it back.
func (c *Chip) upload(addr uint32, data []byte) error {
	if len(data) == 0 || len(data)%4 != 0 {
		return errFirmware
	}
	for len(data) > 0 {
		n := min(len(data), 512)
		m := make([]byte, 8+512) // the message always has this size
		binary.LittleEndian.PutUint32(m, addr)
		binary.LittleEndian.PutUint32(m[4:], uint32(n))
		copy(m[8:], data[:n])
		if _, err := c.request(taskDebug, memWriteMany, m); err != nil {
			return err
		}
		for _, at := range [2]int{0, n - 4} {
			v, err := c.ReadMemory(addr + uint32(at))
			if err != nil {
				return err
			}
			if v != binary.LittleEndian.Uint32(data[at:]) {
				return errVerify
			}
		}
		data = data[n:]
		addr += uint32(n)
	}
	return nil
}

func (c *Chip) setUpUSB() error {
	v, err := c.ReadMemory(0x4020_0024)
	if err != nil || v&0xFFFF != 0x119 {
		return err
	}
	if err := c.write(0x4020_0028, 0x0021_047E); err != nil {
		return err
	}
	return c.write(0x4020_0024, 0x0000_011D)
}

func (c *Chip) setUpSystem() error {
	chip, rom, err := c.ID()
	if err != nil {
		return err
	}
	v, err := c.ReadMemory(0x4050_0000)
	if err != nil {
		return err
	}
	// The top bits of the ID mark a chip with other power settings, and bit
	// 25 is 0 in one that starts from flash.
	if rom != 1 || chip&0xC0 == 0xC0 || v&(1<<25) == 0 {
		return errVersion
	}
	// If the board gives the chip its clock, the PLL needs another setting.
	if v, err = c.ReadMemory(0x4050_0148); err != nil {
		return err
	}
	if v&1 != 0 {
		if v, err = c.ReadMemory(0x4050_5010); err != nil {
			return err
		}
		if v>>29 != 3 {
			if err := c.write(0x4050_5010, v&^(1<<31)|3<<29); err != nil {
				return err
			}
		}
	}
	for _, v := range [2]uint32{4, 6} { // 160 MHz
		if err := c.write(0x4050_0010, v); err != nil {
			return err
		}
	}
	for _, t := range powerTable {
		addr, mask, v := t[0], t[1], t[2]
		if addr == 0x7000_1000 { // because it has no flash
			mask |= 1<<8 | 1<<15
			v |= 1<<8 | 1<<15
		}
		if err := c.writeMask(addr, mask, v); err != nil {
			return err
		}
	}
	return nil
}

// loadSettings writes our tables to where the firmware expects them.
func (c *Chip) loadSettings() error {
	settings, err := c.ReadMemory(addrPointers)
	if err != nil {
		return err
	}
	for _, t := range settingTable {
		if err := c.write(settings+t[0], t[1]); err != nil {
			return err
		}
	}
	for _, t := range []struct {
		pointer uint32
		data    []uint32
	}{{8, ldpcTable[:]}, {12, agcTable[:]}, {16, txGainMap[:]}} {
		addr, err := c.ReadMemory(addrPointers + t.pointer)
		if err != nil {
			return err
		}
		if err := c.upload(addr, words(t.data...)); err != nil {
			return err
		}
	}
	return nil
}

// applyPatch writes the patch table: a block with a description, then
// addresses with the values to write there.
func (c *Chip) applyPatch(table []byte) error {
	const head = 128
	if len(table) < head || len(table)%8 != 0 {
		return errFirmware
	}
	le := binary.LittleEndian
	if err := c.upload(le.Uint32(table), table[:head]); err != nil {
		return err
	}
	for t := table[head:]; len(t) > 0; t = t[8:] {
		if err := c.write(le.Uint32(t), le.Uint32(t[4:])); err != nil {
			return err
		}
	}
	return nil
}

// calibrated returns whether the chip's memory holds a calibration result.
func (c *Chip) calibrated() (bool, error) {
	addr, err := c.ReadMemory(addrPointers + 20)
	if err != nil {
		return false, err
	}
	var v [4]uint32
	for i := range v {
		if v[i], err = c.ReadMemory(addr + uint32(i)*4); err != nil {
			return false, err
		}
	}
	return v[0] == 0 && v[1]&0xFFF0_0000 == 0x8000_0000 && v[2] == 0 && v[3]&0xFFFF_FF00 == 0, nil
}

// runCalibration has the chip measure its transmitter's distortion, with a
// program that runs before the firmware. The result stays in its memory.
func (c *Chip) runCalibration(program []byte) error {
	if ok, err := c.calibrated(); err != nil || ok {
		return err
	}
	if err := c.upload(addrCalibration, program); err != nil {
		return err
	}
	const call = 4 // run it as a function: the answer comes when it's done
	if _, err := c.request(taskDebug, startProgram, words(addrCalibration+9, call)); err != nil {
		return err
	}
	ok, err := c.calibrated()
	if err == nil && !ok {
		err = errCalib
	}
	return err
}

func (c *Chip) startFirmware() error {
	if err := c.writeMask(0x4010_300C, 1, 1); err != nil { // watchdog
		return err
	}
	const dummy = 5 // go on with the program in ROM, now patched
	_, err := c.request(taskDebug, startProgram, words(addrFirmware, dummy))
	return err
}

// setTxPower sets the power for each kind of modulation, in dBm.
func (c *Chip) setTxPower() error {
	m := make([]byte, 95) // the rest is for 5 and 6 GHz
	copy(m, []byte{1,
		20, 20, 20, 20, 20, 20, 20, 20, 18, 18, 16, 16, // 802.11b and g
		20, 20, 20, 20, 18, 18, 16, 16, 16, 16, // n
		20, 20, 20, 20, 18, 18, 16, 16, 16, 16, 15, 15}) // ax
	_, err := c.request(taskMAC, macTxPower, m)
	return err
}

func (c *Chip) setGain() error {
	for _, t := range []struct {
		send, first byte
		data        []uint32
	}{{1, 0, txGainLow[:]}, {1, 16, txGainHigh[:]}, {0, 0, rxGain20[:]}, {0, 32, rxGain40[:]}} {
		m := make([]byte, 4+256)
		copy(m, []byte{t.send, t.first, 16, 0})
		copy(m[4:], words(t.data...))
		if _, err := c.request(taskMAC, macRFConfig, m); err != nil {
			return err
		}
	}
	return nil
}

func (c *Chip) calibrateRadio() error {
	_, err := c.request(taskMAC, macRFCalib, words(0x0F8F, 0, 0x0C34_C008, 0, 0x26_4203, 0))
	return err
}
