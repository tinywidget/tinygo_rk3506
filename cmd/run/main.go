// Command run loads a program into the RAM of a Luckfox Lyra Zero W over its
// serial port, starts it, shows what it prints, and sends it the keys you type.
// Ctrl-C ends it; the program runs on. It writes nothing to the board's flash.
//
//	go run ./cmd/run build/selftest-rk3506.elf
//
// It needs the prompt of the board's own U-Boot. If a program of ours is
// running, it restarts the board by itself; otherwise power the board off and
// on while it waits.
package main

import (
	"bytes"
	"debug/elf"
	_ "embed"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

//go:embed loader.bin
var loader []byte

const (
	loaderAddr  = 0x0300_0000
	programAddr = 0x0208_0000 // as in tinygo/targets/rk3506.ld
)

type port struct {
	fd   int
	seen []byte // everything received since the last clear
	quit chan struct{}
}

func open(name string) (*port, error) {
	fd, err := syscall.Open(name, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	t := syscall.Termios{
		Cflag:  syscall.CS8 | syscall.CREAD | syscall.CLOCAL | syscall.B1500000,
		Ispeed: syscall.B1500000,
		Ospeed: syscall.B1500000,
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TCSETS, uintptr(unsafe.Pointer(&t))); e != 0 {
		return nil, e
	}
	// Two programs reading one port would each get part of the data. With
	// this, opening it a second time fails with "device or resource busy".
	syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TIOCEXCL, 0)
	return &port{fd: fd, quit: make(chan struct{})}, nil
}

// read returns what has arrived, waiting up to 2 ms.
func (p *port) read() []byte {
	var buf [4096]byte
	n, _ := syscall.Read(p.fd, buf[:])
	if n <= 0 {
		time.Sleep(2 * time.Millisecond)
		return nil
	}
	p.seen = append(p.seen, buf[:n]...)
	return buf[:n]
}

func (p *port) write(b []byte) error {
	for len(b) > 0 {
		n, err := syscall.Write(p.fd, b)
		if err == syscall.EAGAIN {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (p *port) wait(want string, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); p.read() {
		if bytes.Contains(p.seen, []byte(want)) {
			return true
		}
	}
	return false
}

// command types one U-Boot command and waits for the next prompt.
func (p *port) command(s string) error {
	p.seen = nil
	p.write([]byte(s + "\r"))
	if !p.wait("\n=> ", 2*time.Second) {
		return fmt.Errorf("no answer to %q: %q", s, p.seen)
	}
	if !bytes.Contains(p.seen, []byte(s)) {
		return fmt.Errorf("sent %q, the board read %q", s, p.seen)
	}
	return nil
}

// prompt presses Ctrl-C until U-Boot shows its prompt. Programs of ours
// restart the board when they receive it.
func (p *port) prompt(d time.Duration) error {
	said := false
	start := time.Now()
	for time.Since(start) < d {
		p.seen = nil
		p.write([]byte{3})
		if p.wait("=> ", 40*time.Millisecond) {
			for len(p.read()) > 0 { // let the rest of it arrive
			}
			time.Sleep(50 * time.Millisecond)
			for len(p.read()) > 0 {
			}
			return p.command("echo ready")
		}
		if !said && time.Since(start) > 4*time.Second {
			fmt.Fprintln(os.Stderr, "waiting for U-Boot: power the board off and on")
			said = true
		}
	}
	return fmt.Errorf("no U-Boot prompt")
}

func (p *port) load(program []byte) error {
	code := append([]byte(nil), loader...)
	for len(code)%4 != 0 {
		code = append(code, 0)
	}
	for i := 0; i < len(code); i += 4 {
		if err := p.command(fmt.Sprintf("mw.l %x %x", loaderAddr+i, binary.LittleEndian.Uint32(code[i:]))); err != nil {
			return err
		}
	}
	// The CPU may not see code that is still in the data cache. Copying more
	// than the cache holds pushes it out.
	if err := p.command(fmt.Sprintf("cp.b %x %x 80000", loaderAddr+0x100000, loaderAddr+0x200000)); err != nil {
		return err
	}
	p.seen = nil
	p.write([]byte(fmt.Sprintf("go %x\r", loaderAddr)))
	if !p.wait("RDY1", 2*time.Second) {
		return fmt.Errorf("the loader didn't start: %q", p.seen)
	}
	var sum uint32
	for _, b := range program {
		sum += uint32(b)
	}
	head := binary.LittleEndian.AppendUint32(nil, programAddr)
	head = binary.LittleEndian.AppendUint32(head, uint32(len(program)))
	head = binary.LittleEndian.AppendUint32(head, sum)
	p.seen = nil
	if err := p.write(append(head, program...)); err != nil {
		return err
	}
	for end := time.Now().Add(5*time.Second + time.Duration(len(program))*10*time.Microsecond); time.Now().Before(end); p.read() {
		if i := bytes.Index(p.seen, []byte("OK")); i >= 0 {
			p.seen = p.seen[i+2:]
			return nil
		}
		if bytes.Contains(p.seen, []byte("BAD")) {
			return fmt.Errorf("the program arrived damaged")
		}
	}
	return fmt.Errorf("the board stopped receiving: %q", p.seen)
}

// forwardKeys sends what is typed to the board, key by key, until Ctrl-C. The
// function it returns puts the terminal back as it was.
func (p *port) forwardKeys() func() {
	ioctl := func(req uintptr, t *syscall.Termios) error {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), req, uintptr(unsafe.Pointer(t))); e != 0 {
			return e
		}
		return nil
	}
	restore := func() {}
	var old syscall.Termios
	if ioctl(syscall.TCGETS, &old) == nil { // a terminal, not a pipe
		raw := old
		raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
		if ioctl(syscall.TCSETS, &raw) == nil {
			restore = func() { ioctl(syscall.TCSETS, &old) }
		}
	}
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				return
			}
			if bytes.IndexByte(buf[:n], 3) >= 0 {
				close(p.quit)
				return
			}
			p.write(buf[:n])
		}
	}()
	return restore
}

// image returns what goes into the board's memory from programAddr on: the
// loaded parts of an ELF file, or a .bin file as it is.
func image(name string) ([]byte, error) {
	f, err := elf.Open(name)
	if err != nil {
		if _, ok := err.(*elf.FormatError); ok {
			return os.ReadFile(name)
		}
		return nil, err
	}
	defer f.Close()
	if f.Machine != elf.EM_ARM || f.Entry != programAddr {
		return nil, fmt.Errorf("%s isn't a program for this board", name)
	}
	var b []byte
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD || p.Filesz == 0 {
			continue
		}
		at := p.Paddr - programAddr
		if p.Paddr < programAddr || at+p.Filesz > loaderAddr-programAddr {
			return nil, fmt.Errorf("%s doesn't fit below the loader", name)
		}
		if end := int(at + p.Filesz); end > len(b) {
			b = append(b, make([]byte, end-len(b))...)
		}
		if _, err := p.ReadAt(b[at:at+p.Filesz], 0); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func run() error {
	name := flag.String("port", "", "serial port (default: the Debugprobe)")
	secs := flag.Float64("t", 0, "stop showing output after this many seconds (0: never)")
	wait := flag.Duration("wait", time.Minute, "how long to wait for U-Boot")
	flag.Parse()
	if flag.NArg() != 1 {
		return fmt.Errorf("usage: run [-port /dev/ttyACM0] [-t seconds] program.elf")
	}
	program, err := image(flag.Arg(0))
	if err != nil {
		return err
	}
	if *name == "" {
		found, _ := filepath.Glob("/dev/serial/by-id/*Debugprobe*")
		if len(found) != 1 {
			return fmt.Errorf("found %d Debugprobes, use -port", len(found))
		}
		*name = found[0]
	}
	p, err := open(*name)
	if err != nil {
		return err
	}
	if err := p.prompt(*wait); err != nil {
		return err
	}
	if err := p.load(program); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "started, %d bytes\n", len(program))
	os.Stdout.Write(p.seen)
	defer p.forwardKeys()()
	for start := time.Now(); *secs == 0 || time.Since(start).Seconds() < *secs; {
		select {
		case <-p.quit:
			return nil
		default:
			os.Stdout.Write(p.read())
		}
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "run:", err)
		os.Exit(1)
	}
}
