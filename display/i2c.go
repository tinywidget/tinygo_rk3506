//go:build rk3506

package display

import (
	"errors"
	"time"
)

// I2C2, which goes to the display connector. U-Boot has set its pins and speed
// (100 kHz). The TRM describes the registers in chapter 32.
const (
	i2c2       = uintptr(0xFF06_0000)
	i2cCon     = i2c2 + 0x00
	i2cMRXAddr = i2c2 + 0x08
	i2cMRXReg  = i2c2 + 0x0C
	i2cMTXCnt  = i2c2 + 0x10
	i2cMRXCnt  = i2c2 + 0x14
	i2cIEN     = i2c2 + 0x18
	i2cIPD     = i2c2 + 0x1C
	i2cTX      = i2c2 + 0x100
	i2cRX      = i2c2 + 0x200

	conEnable  = 1 << 0
	conRead    = 1 << 1 // send MRXADDR, then receive
	conStart   = 1 << 3
	conStop    = 1 << 4
	conLastNAK = 1 << 5 // refuse the byte after the last one, to end a read

	ipdSent     = 1 << 2
	ipdReceived = 1 << 3
	ipdStart    = 1 << 4
	ipdStop     = 1 << 5
	ipdNAK      = 1 << 6
)

var errI2C = errors.New("display: no answer from the panel's control chip")

func i2cWait(event uint32) error {
	for t := time.Now(); time.Since(t) < 20*time.Millisecond; {
		got := load(i2cIPD)
		if got&ipdNAK != 0 {
			store(i2cIPD, ipdNAK)
			return errI2C
		}
		if got&event != 0 {
			store(i2cIPD, event)
			return nil
		}
	}
	return errI2C
}

func i2cStart(mode uint32) error {
	tuning := load(i2cCon) &^ 0xFF
	store(i2cIEN, 0)
	store(i2cIPD, 0x7F)
	store(i2cCon, tuning|conEnable|mode|conStart)
	err := i2cWait(ipdStart)
	if err == nil {
		store(i2cCon, tuning|conEnable|mode)
	}
	return err
}

func i2cStop() error {
	tuning := load(i2cCon) &^ 0xFF
	store(i2cIPD, 0x7F)
	store(i2cCon, tuning|conEnable|conStop)
	err := i2cWait(ipdStop)
	store(i2cCon, tuning)
	return err
}

// i2cDo sends a start, does the transfer that begin sets off, and sends a stop.
func i2cDo(mode uint32, begin func(), done uint32) error {
	finishTouch()
	err := i2cStart(mode)
	if err == nil {
		begin()
		err = i2cWait(done)
	}
	if stop := i2cStop(); err == nil {
		err = stop
	}
	return err
}

func i2cSend(data uint32, n uint32) error {
	return i2cDo(0, func() {
		store(i2cTX, data)
		store(i2cMTXCnt, n)
	}, ipdSent)
}

func i2cWrite(addr, reg, value byte) error {
	return i2cSend(uint32(addr)<<1|uint32(reg)<<8|uint32(value)<<16, 3)
}

// i2cRead sends the register number and reads in a transfer of its own, with
// a pause, as Linux does for this chip.
func i2cRead(addr, reg byte) (byte, error) {
	if err := i2cSend(uint32(addr)<<1|uint32(reg)<<8, 2); err != nil {
		return 0, err
	}
	time.Sleep(5 * time.Millisecond)
	store(i2cMRXAddr, uint32(addr)<<1|1|1<<24)
	store(i2cMRXReg, 0)
	err := i2cDo(conRead|conLastNAK, func() { store(i2cMRXCnt, 1) }, ipdReceived)
	return byte(load(i2cRX)), err
}
