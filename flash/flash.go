// Package flash reads, erases and writes the board's own flash, a Winbond
// W25N02KV with 256 MB. U-Boot and Linux are on it too, so mind the addresses.
//
// It is a NAND flash: whole blocks are erased, whole pages are written, once
// after each erase. A block lasts for about 100,000 erases. Some are bad from
// the start, or go bad; this package doesn't replace them with others.
package flash

import (
	"errors"
	"time"
)

const (
	PageSize      = 2048 // bytes
	PagesPerBlock = 64
	BlockSize     = PagesPerBlock * PageSize
	Blocks        = 2048
)

var (
	// ErrDamaged means that a page has more wrong bits than the chip can
	// correct, for example because the power went while it was written.
	ErrDamaged = errors.New("flash: a page can't be read")

	errAddress = errors.New("flash: outside of the flash, or too long")
	errBusy    = errors.New("flash: the chip doesn't get ready")
	errErase   = errors.New("flash: a block can't be erased")
	errWrite   = errors.New("flash: a page can't be written")
)

// An op is one command to the chip, with an address and data for it or from it.
type op struct {
	code      byte
	addrBytes int
	addr      uint32
	out, in   []byte
}

type bus interface{ do(op) error }

// The chip's commands and registers.
const (
	cmdGet     = 0x0F // a register
	cmdSet     = 0x1F
	cmdID      = 0x9F
	cmdLoad    = 0x13 // a page into the chip's buffer
	cmdFetch   = 0x0B // from the buffer
	cmdEnable  = 0x06 // the next erase or write
	cmdErase   = 0xD8
	cmdFill    = 0x02 // the buffer
	cmdProgram = 0x10 // the buffer into a page

	regLock   = 0xA0
	regConfig = 0xB0
	regStatus = 0xC0

	configECC = 1 << 4

	statusBusy       = 1 << 0
	statusEraseError = 1 << 2
	statusWriteError = 1 << 3
	statusECC        = 3 << 4
	statusDamaged    = 2 << 4 // the others are fine or corrected
)

// Chip is the flash. Only one goroutine at a time may use it.
type Chip struct {
	bus  bus
	reg  [1]byte
	page [PageSize]byte
}

func open(b bus) (*Chip, error) {
	c := &Chip{bus: b}
	if _, err := c.ready(); err != nil { // U-Boot may have left it busy
		return nil, err
	}
	var id [3]byte
	if err := b.do(op{code: cmdID, addrBytes: 1, in: id[:]}); err != nil {
		return nil, err
	}
	if id != [3]byte{0xEF, 0xAA, 0x22} {
		return nil, errors.New("flash: not the chip that this package knows")
	}
	config, err := c.get(regConfig)
	if err != nil {
		return nil, err
	}
	if config&configECC == 0 {
		if err := c.set(regConfig, config|configECC); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *Chip) get(reg uint32) (byte, error) {
	err := c.bus.do(op{code: cmdGet, addrBytes: 1, addr: reg, in: c.reg[:]})
	return c.reg[0], err
}

func (c *Chip) set(reg uint32, v byte) error {
	c.reg[0] = v
	return c.bus.do(op{code: cmdSet, addrBytes: 1, addr: reg, out: c.reg[:]})
}

// ready waits until the chip has done its work and returns its status.
func (c *Chip) ready() (byte, error) {
	for start := time.Now(); ; time.Sleep(20 * time.Microsecond) {
		// Other goroutines may take long, so look at the clock first.
		late := time.Since(start) > 100*time.Millisecond
		s, err := c.get(regStatus)
		if err != nil || s&statusBusy == 0 {
			return s, err
		}
		if late {
			return s, errBusy
		}
	}
}

// Read reads the start of a page.
func (c *Chip) Read(page int, p []byte) error { return c.read(page, 0, p) }

func (c *Chip) read(page, column int, p []byte) error {
	if page < 0 || page >= Blocks*PagesPerBlock || len(p) > PageSize {
		return errAddress
	}
	if err := c.bus.do(op{code: cmdLoad, addrBytes: 3, addr: uint32(page)}); err != nil {
		return err
	}
	status, err := c.ready()
	if err != nil {
		return err
	}
	// The third byte is one that the chip ignores.
	if err := c.bus.do(op{code: cmdFetch, addrBytes: 3, addr: uint32(column) << 8, in: p}); err != nil {
		return err
	}
	if status&statusECC == statusDamaged {
		return ErrDamaged
	}
	return nil
}

// Bad returns whether a block is marked as bad.
func (c *Chip) Bad(block int) (bool, error) {
	var mark [1]byte // behind the first page's data
	err := c.read(block*PagesPerBlock, PageSize, mark[:])
	if err == ErrDamaged {
		err = nil
	}
	return mark[0] != 0xFF, err
}

// Erase sets all of a block to 0xFF. It refuses bad blocks.
func (c *Chip) Erase(block int) error {
	if block < 0 || block >= Blocks {
		return errAddress
	}
	if bad, err := c.Bad(block); err != nil {
		return err
	} else if bad {
		return errErase
	}
	return c.change(op{code: cmdErase, addrBytes: 3, addr: uint32(block * PagesPerBlock)}, statusEraseError, errErase)
}

// Write writes a page that is erased. What p doesn't fill stays 0xFF.
func (c *Chip) Write(page int, p []byte) error {
	if page < 0 || page >= Blocks*PagesPerBlock || len(p) > PageSize {
		return errAddress
	}
	defer clear(c.page[:]) // it may be a secret
	for i := copy(c.page[:], p); i < PageSize; i++ {
		c.page[i] = 0xFF
	}
	if err := c.enable(); err != nil {
		return err
	}
	if err := c.bus.do(op{code: cmdFill, addrBytes: 2, out: c.page[:]}); err != nil {
		return err
	}
	return c.finish(op{code: cmdProgram, addrBytes: 3, addr: uint32(page)}, statusWriteError, errWrite)
}

func (c *Chip) change(o op, bad byte, failed error) error {
	if err := c.enable(); err != nil {
		return err
	}
	return c.finish(o, bad, failed)
}

// enable allows one erase or write.
func (c *Chip) enable() error {
	if err := c.set(regLock, 0); err != nil {
		return err
	}
	return c.bus.do(op{code: cmdEnable})
}

func (c *Chip) finish(o op, bad byte, failed error) error {
	if err := c.bus.do(o); err != nil {
		return err
	}
	status, err := c.ready()
	if err == nil && status&bad != 0 {
		err = failed
	}
	return err
}
