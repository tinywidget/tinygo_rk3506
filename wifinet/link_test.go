// SPDX-License-Identifier: GPL-2.0-only

package wifinet

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/dhcp/dhcpv4"
	"github.com/soypat/lneto/ipv4"
	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/tcp/congestion"
	"github.com/soypat/lneto/x/xnet"

	"tinygo_rk3506/aic8800"
)

var (
	routerIP = netip.MustParseAddr("192.168.7.1")
	errGone  = errors.New("gone")
)

// world is a radio with a network of one router, which is all servers too.
type world struct {
	t            *testing.T
	toUs, toThem chan []byte
	up           atomic.Bool
	loseOut      losses
	loseIn       losses
	fromThem     func(frame []byte) // changes frames to us, if not nil
	drop         func(frame []byte) bool
	users        atomic.Int32 // calls going on
	stack        xnet.StackAsync
	sockets      xnet.StackGo
}

func newWorld(t *testing.T, lease uint32) *world {
	w := &world{t: t, toUs: make(chan []byte, 64), toThem: make(chan []byte, 64)}
	start := time.Now()
	clock := func() int64 { return int64(time.Since(start)) }
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(w.stack.Reset(xnet.StackConfig{
		Hostname: "router", HardwareAddress: [6]byte{2, 0, 0, 0, 0, 1}, StaticAddress4: routerIP.As4(),
		RandSeed: 1, MTU: mtu, MaxActiveTCPPorts: 8, MaxActiveUDPPorts: 8, ICMPQueueLimit: 4, Nanotime: clock,
	}))
	check(w.stack.EnableICMP(true))
	w.stack.SetSubnet4(routerIP.As4(), 24)
	if lease > 0 {
		sv := new(dhcpv4.Server)
		check(sv.Configure(dhcpv4.ServerConfig{
			ServerAddr: routerIP.As4(), Gateway: routerIP.As4(), LeaseSeconds: lease,
			Subnet: ipv4.PrefixFrom(routerIP.As4(), 24),
		}))
		check(w.stack.RegisterUDPBroadcast4(sv, dhcpv4.DefaultClientPort))
	}
	p, err := w.stack.NewTCPPool(xnet.TCPPoolConfig{
		PoolSize: 12, QueueSize: 16, TxBufSize: 16384, RxBufSize: 16384,
		EstablishedTimeout: time.Second, ClosingTimeout: time.Second,
		NewBackoff: func() lneto.BackoffStrategy { return pause },
		NewPolicy: func() tcp.Policy {
			c := new(congestion.CUBIC)
			c.Configure(congestion.CUBICConfig{Nanotime: clock})
			return c
		},
	})
	check(err)
	u, err := w.stack.NewUDPPool(xnet.UDPPoolConfig{
		PoolSize: 4, ClosingTimeout: time.Second, NewBackoff: func() lneto.BackoffStrategy { return pause },
	})
	check(err)
	w.sockets = w.stack.StackGo(pause, xnet.StackGoConfig{TCPPool: p, UDPPool: u})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		b := make([]byte, mtu+14)
		for {
			select {
			case <-stop:
				return
			case f := <-w.toThem:
				w.stack.IngressEthernet(f)
			case <-time.After(200 * time.Microsecond):
			}
			for {
				n, err := w.stack.EgressEthernet(b)
				if n == 0 || err != nil {
					break
				}
				if w.fromThem != nil {
					w.fromThem(b[:n])
				}
				if w.loseIn.pass() {
					w.give(b[:n])
				}
			}
		}
	}()
	t.Cleanup(func() { close(stop); wg.Wait() })
	return w
}

// give sends us a frame.
func (w *world) give(f []byte) {
	if w.up.Load() {
		select {
		case w.toUs <- bytes.Clone(f):
		default:
		}
	}
}

// losses drops each n-th frame, if n isn't 0.
type losses struct{ n, count atomic.Int32 }

func (l *losses) pass() bool {
	n := l.n.Load()
	return n == 0 || l.count.Add(1)%n != 0
}

// alone checks that only one goroutine uses the radio.
func (w *world) alone() func() {
	if w.users.Add(1) != 1 {
		w.t.Error("two goroutines use the radio")
	}
	return func() { w.users.Add(-1) }
}

func (w *world) Scan() ([]aic8800.Network, error) {
	defer w.alone()()
	return []aic8800.Network{{Name: "home"}}, nil
}

func (w *world) Connect(name, password string) (aic8800.Network, error) {
	defer w.alone()()
	if password != "secret" {
		return aic8800.Network{}, aic8800.ErrPassword
	}
	w.up.Store(true)
	return aic8800.Network{Name: name, Channel: 6}, nil
}

func (w *world) Disconnect() error {
	defer w.alone()()
	w.up.Store(false)
	return nil
}

func (w *world) Send(f []byte) error {
	defer w.alone()()
	if !w.up.Load() {
		return errGone
	}
	if w.loseOut.pass() && (w.drop == nil || !w.drop(f)) {
		select {
		case w.toThem <- bytes.Clone(f):
		default:
		}
	}
	return nil
}

func (w *world) Receive(d time.Duration) ([]byte, error) {
	defer w.alone()()
	if !w.up.Load() {
		return nil, errGone
	}
	select {
	case f := <-w.toUs:
		return f, nil
	default:
	}
	select {
	case f := <-w.toUs:
		return f, nil
	case <-time.After(d):
		return nil, nil
	}
}

// listen has the router serve a TCP port.
func (w *world) listen(port uint16, serve func(net.Conn)) {
	c, err := w.sockets.SocketNetip(context.Background(), "tcp", xnet.AF_INET, xnet.SOCK_STREAM, netip.AddrPortFrom(routerIP, port), netip.AddrPort{})
	if err != nil {
		w.t.Fatal(err)
	}
	l := c.(net.Listener)
	w.t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
}

// names has the router answer all DNS questions but the first few.
func (w *world) names(answer [4]byte, ignore int) {
	c, err := w.sockets.SocketNetip(context.Background(), "udp", xnet.AF_INET, xnet.SOCK_DGRAM, netip.AddrPortFrom(routerIP, 53), netip.AddrPort{})
	if err != nil {
		w.t.Fatal(err)
	}
	p := c.(net.PacketConn)
	w.t.Cleanup(func() { p.Close() })
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := p.ReadFrom(b)
			if err != nil {
				return
			}
			if ignore > 0 {
				ignore--
				continue
			}
			end := 12
			for end < n && b[end] != 0 {
				end += int(b[end]) + 1
			}
			r := bytes.Clone(b[:end+5])
			r[2], r[3] = 0x81, 0x80
			copy(r[6:12], []byte{0, 1, 0, 0, 0, 0})
			r = append(r, 0xC0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
			p.WriteTo(append(r, answer[:]...), from)
		}
	}()
}

func echo(c net.Conn) { io.Copy(c, c); c.Close() }

func init() {
	entropy = func(b []byte) error { _, err := rand.Read(b); return err }
}

func open(t *testing.T, w *world) *Link {
	l, err := newLink(w, [6]byte{2, 0, 0, 0, 0, 2}, "board")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Leave() })
	return l
}

func join(t *testing.T, l *Link) {
	t.Helper()
	if err := l.Join("home", "secret"); err != nil {
		t.Fatal(err)
	}
}

func dial(t *testing.T, l *Link, port uint16) int {
	t.Helper()
	fd, err := l.Socket(xnet.AF_INET, xnet.SOCK_STREAM, 6)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.sockets.Connect(fd, "", netip.AddrPortFrom(routerIP, port)); err != nil {
		t.Fatal(err)
	}
	return fd
}

// exchangeData sends and gets back n bytes.
func exchangeData(t *testing.T, l *Link, fd, n int) {
	t.Helper()
	data := make([]byte, n)
	rand.Read(data)
	limit := time.Now().Add(20 * time.Second)
	go l.Send(fd, data, 0, limit)
	got := make([]byte, 0, n)
	b := make([]byte, 4000)
	for len(got) < n {
		k, err := l.Recv(fd, b, 0, limit)
		if err != nil {
			t.Fatalf("after %d bytes: %v", len(got), err)
		}
		got = append(got, b[:k]...)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("the data came back changed")
	}
}

func TestJoin(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3600)
	l := open(t, w)
	var states []State
	var mu sync.Mutex
	l.OnChange(func() { s := l.Status().State; mu.Lock(); states = append(states, s); mu.Unlock() })
	if _, err := l.Addr(); err != ErrNotJoined {
		t.Error("address before joining:", err)
	}
	if _, err := l.GetHostByName("example.org"); err != ErrNotJoined {
		t.Error("name before joining:", err)
	}
	if err := l.Join("home", "wrong"); err != aic8800.ErrPassword {
		t.Error("wrong password:", err)
	}
	if s := l.Status(); s.State != Idle {
		t.Error("state after a wrong password:", s)
	}
	join(t, l)
	s := l.Status()
	if s.State != Joined || !netip.MustParsePrefix("192.168.7.0/24").Contains(s.Address) || s.Network.Channel != 6 {
		t.Error("status", s)
	}
	if hw := l.stack.GatewayHardwareAddr(); hw != [6]byte{2, 0, 0, 0, 0, 1} {
		t.Errorf("router's hardware address %x", hw)
	}
	if n, err := l.Scan(); err != nil || len(n) != 1 {
		t.Error("scan", n, err)
	}
	if err := l.Leave(); err != nil || l.Status().State != Idle {
		t.Error("leave", err, l.Status())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(states) < 5 || states[len(states)-1] != Idle || states[len(states)-2] != Joined {
		t.Error("changes", states)
	}
}

func TestNoAddress(t *testing.T) {
	old := addressTime
	addressTime = 300 * time.Millisecond
	defer func() { addressTime = old }()
	w := newWorld(t, 0)
	l := open(t, w)
	if err := l.Join("home", "secret"); err != ErrNoAddress {
		t.Error(err)
	}
	if w.up.Load() || l.Status().State != Idle {
		t.Error("still connected")
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3600)
	w.names([4]byte{10, 1, 2, 3}, 1) // so it has to ask twice
	l := open(t, w)
	join(t, l)
	if a, err := l.GetHostByName("api.example.org"); err != nil || a.String() != "10.1.2.3" {
		t.Error(a, err)
	}
	errs := make(chan error)
	for range 3 * lookups {
		go func() { _, err := l.GetHostByName("example.org"); errs <- err }()
	}
	for range 3 * lookups {
		if err := <-errs; err != nil {
			t.Error("many at once:", err)
		}
	}
	if a, err := l.GetHostByName("1.2.3.4"); err != nil || a.String() != "1.2.3.4" {
		t.Error(a, err)
	}
}

func TestTCP(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3600)
	w.listen(7, echo)
	l := open(t, w)
	join(t, l)
	// More connections than there are at once, to see that they come back.
	for range 3 * connections {
		fd := dial(t, l, 7)
		exchangeData(t, l, fd, 5000)
		if err := l.Close(fd); err != nil {
			t.Fatal(err)
		}
	}
	fd := dial(t, l, 7)
	exchangeData(t, l, fd, 1<<20)
	if _, err := l.Recv(fd, make([]byte, 1), 0, time.Now().Add(50*time.Millisecond)); err == nil {
		t.Error("no error after the deadline")
	}
	exchangeData(t, l, fd, 1000) // works again after that
	l.Close(fd)
}

func TestTCPWithLosses(t *testing.T) {
	for _, c := range []struct {
		name    string
		out, in int32
	}{{"out", 29, 0}, {"in", 0, 29}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, 3600)
			w.listen(7, echo)
			l := open(t, w)
			join(t, l)
			w.loseOut.n.Store(c.out)
			w.loseIn.n.Store(c.in)
			fd := dial(t, l, 7)
			exchangeData(t, l, fd, 300<<10)
			l.Close(fd)
		})
	}
}

func TestOneWayWithLosses(t *testing.T) {
	t.Parallel()
	const size = 300 << 10
	data := make([]byte, size)
	rand.Read(data)
	received := make(chan []byte, 1)
	w := newWorld(t, 3600)
	w.listen(8, func(c net.Conn) { c.Write(data); c.Close() })
	w.listen(9, func(c net.Conn) { b, _ := io.ReadAll(c); received <- b; c.Close() })
	l := open(t, w)
	join(t, l)
	w.loseOut.n.Store(31)
	w.loseIn.n.Store(29)
	limit := time.Now().Add(20 * time.Second)

	fd := dial(t, l, 8)
	var got []byte
	b := make([]byte, 4000)
	for {
		n, err := l.Recv(fd, b, 0, limit)
		got = append(got, b[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("after %d bytes: %v", len(got), err)
		}
	}
	if !bytes.Equal(got, data) {
		t.Error("wrong data received", len(got))
	}
	l.Close(fd)

	fd = dial(t, l, 9)
	if n, err := l.Send(fd, data, 0, limit); n != size || err != nil {
		t.Fatal(n, err)
	}
	l.Close(fd) // what is still unsent has to arrive nevertheless
	select {
	case b := <-received:
		if !bytes.Equal(b, data) {
			t.Error("wrong data sent", len(b))
		}
	case <-time.After(20 * time.Second):
		t.Error("the end of the data doesn't arrive")
	}
}

// Like the server of the weather forecast: it accepts connections with a
// window of 0, opens that a bit later and drops what comes before.
func TestServerThatOpensLater(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3600)
	be := binary.BigEndian
	set := func(f []byte, at int, v uint16) { // in the TCP header, with its checksum
		sum := uint32(^be.Uint16(f[50:])) + uint32(^be.Uint16(f[34+at:])) + uint32(v)
		sum = sum&0xFFFF + sum>>16
		be.PutUint16(f[50:], ^uint16(sum&0xFFFF+sum>>16))
		be.PutUint16(f[34+at:], v)
	}
	isTCP := func(f []byte) bool { return len(f) >= 54 && f[12] == 8 && f[13] == 0 && f[23] == 6 }
	var opened atomic.Bool
	w.fromThem = func(f []byte) {
		if !isTCP(f) || f[47] != 0x12 {
			return
		}
		later := bytes.Clone(f)
		set(later, 6, be.Uint16(later[40:])+1)
		set(later, 12, be.Uint16(later[46:])&0xFF00|0x10)
		set(f, 14, 0)
		time.AfterFunc(50*time.Millisecond, func() { opened.Store(true); w.give(later) })
	}
	w.drop = func(f []byte) bool {
		return isTCP(f) && int(be.Uint16(f[16:]))-20-int(f[46]>>4)*4 > 0 && !opened.Load()
	}
	w.listen(7, echo)
	l := open(t, w)
	join(t, l)
	fd := dial(t, l, 7)
	begin := time.Now()
	exchangeData(t, l, fd, 44)
	if d := time.Since(begin); d > 500*time.Millisecond {
		t.Error("the answer took", d)
	}
	l.Close(fd)
}

func TestLost(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3600)
	w.listen(7, echo)
	l := open(t, w)
	join(t, l)
	fd := dial(t, l, 7)
	exchangeData(t, l, fd, 1000)
	ended := make(chan error)
	go func() {
		_, err := l.Recv(fd, make([]byte, 10), 0, time.Time{})
		ended <- err
	}()
	time.Sleep(20 * time.Millisecond)
	w.up.Store(false)
	select {
	case err := <-ended:
		if err == nil {
			t.Error("no error from the lost connection")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reading hangs after the network was lost")
	}
	if s := l.Status(); s.State != Lost || s.Err != errGone || s.Address.IsValid() {
		t.Error("status", s)
	}
	l.Close(fd)
	fd, _ = l.Socket(xnet.AF_INET, xnet.SOCK_STREAM, 6)
	if err := l.sockets.Connect(fd, "", netip.AddrPortFrom(routerIP, 7)); err != ErrNotJoined {
		t.Error("dialling without a network:", err)
	}
	l.Close(fd)
	join(t, l)
	fd = dial(t, l, 7)
	exchangeData(t, l, fd, 1000)
	l.Close(fd)
}

func TestLeaseIsExtended(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4) // seconds, so it's renewed after 2
	w.listen(7, echo)
	l := open(t, w)
	join(t, l)
	fd := dial(t, l, 7)
	for start := time.Now(); time.Since(start) < 7*time.Second; time.Sleep(200 * time.Millisecond) {
		if s := l.Status(); s.State != Joined {
			t.Fatal("status", s)
		}
		exchangeData(t, l, fd, 100)
	}
	l.Close(fd)
}
