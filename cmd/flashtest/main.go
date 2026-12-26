//go:build rk3506

// Command flashtest reads the partition that the board starts from, and
// prints its checksum. Then it erases and writes the partition's last two
// blocks, but only if they are empty: the weather app has its settings there.
package main

import (
	"crypto/sha256"
	"fmt"
	"time"

	"tinygo_rk3506/flash"
)

const (
	boot = 8 << 20 / flash.BlockSize  // the partition's first block
	end  = 20 << 20 / flash.BlockSize // behind its last one
	size = 0x980000                   // how much of it to read
)

func main() {
	c, err := flash.Open()
	if err != nil {
		fmt.Println("FAIL", err)
		return
	}
	buf := make([]byte, flash.PageSize)
	start, sum := time.Now(), sha256.New()
	var reading time.Duration
	for page := range size / flash.PageSize {
		t := time.Now()
		err := c.Read(boot*flash.PagesPerBlock+page, buf)
		reading += time.Since(t)
		if err != nil {
			fmt.Println("FAIL page", page, err)
			return
		}
		sum.Write(buf)
	}
	fmt.Printf("sha256 %x\n%d bytes, reading took %d ms of %d\n", sum.Sum(nil), size,
		reading.Milliseconds(), time.Since(start).Milliseconds())

	for block := end - 2; block < end; block++ {
		if n := used(c, block, buf); n != 0 {
			fmt.Println("block", block, "is in use, so there is no write test:", n)
			return
		}
	}
	for round := range 3 {
		for block := end - 2; block < end; block++ {
			for i := range buf {
				buf[i] = byte(i*7 + i>>8 + round + block)
			}
			want := sha256.Sum256(buf)
			t0 := time.Now()
			err := c.Write(block*flash.PagesPerBlock, buf)
			t1 := time.Now()
			clear(buf)
			err2 := c.Read(block*flash.PagesPerBlock, buf)
			same := sha256.Sum256(buf) == want
			t2 := time.Now()
			err3 := c.Erase(block)
			t3 := time.Now()
			empty := used(c, block, buf) == 0
			if err != nil || err2 != nil || err3 != nil || !same || !empty {
				fmt.Println("FAIL block", block, err, err2, err3, same, empty)
				return
			}
			fmt.Println("block", block, "written in", t1.Sub(t0), "- erased in", t3.Sub(t2))
		}
	}
	fmt.Println("PASS")
}

// used counts the pages of a block that aren't empty.
func used(c *flash.Chip, block int, buf []byte) (n int) {
	for page := range flash.PagesPerBlock {
		err := c.Read(block*flash.PagesPerBlock+page, buf)
		empty := err == nil
		for _, b := range buf {
			empty = empty && b == 0xFF
		}
		if !empty {
			n++
		}
	}
	return n
}
