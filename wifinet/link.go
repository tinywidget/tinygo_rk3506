// SPDX-License-Identifier: GPL-2.0-only

// Package wifinet gives programs the internet over the Wi-Fi chip: an address
// by DHCP, names by DNS, TCP and UDP (IPv4). After Join, TinyGo's net package
// works. The protocols come from github.com/soypat/lneto.
//
// lneto ignores acknowledgements in segments that arrive out of order. If both
// ends use it, and send at the same time, and both lose something, the
// connection can stall. Other systems recover from that.
package wifinet

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"runtime"
	"sync"
	"time"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/dhcp/dhcpv4"
	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/x/xnet"

	"tinygo_rk3506/aic8800"
)

const (
	mtu         = 1500
	connections = 8
	receiveSize = 32 << 10 // per TCP connection
	sendSize    = 16 << 10
	burst       = 32 // frames in one direction before the other gets its turn
	listenTime  = 300 * time.Microsecond
	leaseEvery  = 100 * time.Millisecond
	routerEvery = 500 * time.Millisecond
	dialTime    = 3 * time.Second // per try
	dialTries   = 3
	lookups     = 4               // at once
	lookupTime  = 2 * time.Second // per try
	lookupTries = 3
)

var addressTime = 20 * time.Second // for DHCP and finding the router

var (
	ErrNoAddress = errors.New("wifinet: the network gave out no address")
	ErrNotJoined = errors.New("wifinet: not in a network")
	ErrNoHost    = errors.New("wifinet: no address for that name")
)

// State is what a Link is doing.
type State uint8

const (
	Idle    State = iota
	Joining       // logging in or getting an address
	Joined        // net works
	Lost          // the connection ended by itself; Join again
)

// Status tells about the connection.
type Status struct {
	State   State
	Network aic8800.Network
	Address netip.Addr // while Joined
	Err     error      // why it's Lost
}

// radio is the part of aic8800.Chip that a Link needs.
type radio interface {
	Scan() ([]aic8800.Network, error)
	Connect(name, password string) (aic8800.Network, error)
	Disconnect() error
	Send(frame []byte) error
	Receive(timeout time.Duration) ([]byte, error)
}

// entropy fills b with random numbers.
var entropy = aic8800.Random

// Link connects the network protocols with the chip. All methods can be
// called from several goroutines.
type Link struct {
	radio radio
	stack xnet.StackAsync
	*sockets

	joining sync.Mutex  // held by Join and Leave
	work    chan func() // for run, the only goroutine that uses the radio

	mu       sync.Mutex
	status   Status
	onChange func()

	// The rest belongs to run.
	linked     bool // the radio has a connection
	leased     bool
	leaseCheck time.Time     // when to look after the lease next
	leaseWait  time.Duration // until it has to be renewed
	router     netip.Addr    // while its hardware address isn't known
	routerAsk  time.Time
}

// New makes a Link from a started chip and its Info.Address, and lets the net
// package use it. The Link is then the only one that may use the chip. The
// network sees the host name.
func New(chip *aic8800.Chip, address [6]byte, host string) (*Link, error) {
	l, err := newLink(chip, address, host)
	if err == nil {
		register(l)
	}
	return l, err
}

func newLink(r radio, address [6]byte, host string) (*Link, error) {
	if host == "" {
		return nil, errors.New("wifinet: no host name")
	}
	l := &Link{radio: r, work: make(chan func())}
	start := time.Now()
	clock := func() int64 { return int64(time.Since(start)) }
	seed := make([]byte, 8)
	if err := entropy(seed); err != nil {
		return nil, err
	}
	err := l.stack.Reset(xnet.StackConfig{
		RandSeed:        int64(binary.LittleEndian.Uint64(seed) | 1),
		HardwareAddress: address,
		Hostname:        host,
		Entropy: func(b []byte) (int, error) {
			if err := entropy(b); err != nil {
				return 0, err
			}
			return len(b), nil
		},
		ICMPQueueLimit:    4,
		MaxActiveTCPPorts: 2 * connections,
		MaxActiveUDPPorts: connections + 4, // DHCP and DNS too
		MaxDNSLookups:     lookups,
		MTU:               mtu,
		Nanotime:          clock,
	})
	if err != nil {
		return nil, err
	}
	if err := l.stack.EnableICMP(true); err != nil { // answer pings
		return nil, err
	}
	pool, err := l.stack.NewTCPPool(xnet.TCPPoolConfig{
		PoolSize:           connections,
		QueueSize:          sendSize / 1024,
		TxBufSize:          sendSize,
		RxBufSize:          receiveSize,
		EstablishedTimeout: 10 * time.Second,
		ClosingTimeout:     10 * time.Second,
		NewBackoff:         func() lneto.BackoffStrategy { return pause },
		NewPolicy:          func() tcp.Policy { return newPolicy(clock) },
	})
	if err != nil {
		return nil, err
	}
	udp, err := l.stack.NewUDPPool(xnet.UDPPoolConfig{
		PoolSize:       connections,
		ClosingTimeout: 5 * time.Second,
		NewBackoff:     func() lneto.BackoffStrategy { return pause },
	})
	if err != nil {
		return nil, err
	}
	l.sockets = newSockets(l, pool, udp)
	go l.run()
	return l, nil
}

// pause is how long lneto waits before it looks again.
func pause(tries uint) time.Duration {
	return min(100*time.Microsecond<<min(tries, 6), 2*time.Millisecond)
}

// do runs f where the radio may be used.
func (l *Link) do(f func()) {
	done := make(chan struct{})
	l.work <- func() { f(); close(done) }
	<-done
}

// Scan lists the networks around. Connections pause for that time.
func (l *Link) Scan() (n []aic8800.Network, err error) {
	l.do(func() { n, err = l.radio.Scan() })
	return n, err
}

// Join connects to a network and gets an address. The password is "" if there
// is none. It leaves the network before, if any, which ends all connections.
func (l *Link) Join(name, password string) error {
	l.joining.Lock()
	defer l.joining.Unlock()
	var err error
	l.do(func() {
		l.drop()
		l.set(Status{State: Joining, Network: aic8800.Network{Name: name}})
		var n aic8800.Network
		if n, err = l.radio.Connect(name, password); err != nil {
			l.set(Status{})
			return
		}
		l.linked = true
		l.set(Status{State: Joining, Network: n})
	})
	if err != nil {
		return err
	}
	for start := time.Now(); time.Since(start) < addressTime; time.Sleep(5 * time.Millisecond) {
		switch s := l.Status(); s.State {
		case Joined:
			return nil
		case Lost:
			return s.Err
		}
	}
	l.leave()
	return ErrNoAddress
}

// Leave disconnects from the network. That ends all connections.
func (l *Link) Leave() error {
	l.joining.Lock()
	defer l.joining.Unlock()
	return l.leave()
}

func (l *Link) leave() (err error) {
	l.do(func() {
		if l.linked {
			err = l.radio.Disconnect()
		}
		l.drop()
		l.set(Status{})
	})
	return err
}

// Status tells how the connection is, without waiting.
func (l *Link) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status
}

// OnChange sets the function to call when Status has changed. It must return
// soon and not call Scan, Join or Leave.
func (l *Link) OnChange(f func()) {
	l.mu.Lock()
	l.onChange = f
	l.mu.Unlock()
}

func (l *Link) set(s Status) {
	l.mu.Lock()
	changed := l.status.State != s.State || l.status.Address != s.Address || l.status.Network != s.Network
	l.status = s
	f := l.onChange
	l.mu.Unlock()
	if changed && f != nil {
		f()
	}
}

func (l *Link) run() {
	frame := make([]byte, mtu+14)
	for {
		if !l.linked {
			(<-l.work)()
			continue
		}
		select {
		case f := <-l.work:
			f()
			continue
		default:
		}
		err := l.exchange(frame)
		if err == nil {
			l.lookAfterLease(time.Now())
			runtime.Gosched()
			continue
		}
		s := Status{State: Lost, Network: l.Status().Network, Err: err}
		l.drop()
		l.set(s)
	}
}

// exchange passes frames between the radio and the protocols.
func (l *Link) exchange(frame []byte) error {
	wait := listenTime
	for range burst {
		f, err := l.radio.Receive(wait)
		if err != nil {
			return err
		}
		if f == nil {
			break
		}
		wait = 0
		l.stack.IngressEthernet(f) // an error means that it's not for us
	}
	for range burst {
		n, err := l.stack.EgressEthernet(frame)
		if err != nil || n == 0 {
			break // one connection's trouble, which that one tells
		}
		if err := l.radio.Send(frame[:n]); err != nil {
			return err
		}
	}
	return nil
}

// drop forgets the network.
func (l *Link) drop() {
	l.linked = false
	l.stack.DHCPv4Abort()
	l.dropAddress()
}

func (l *Link) dropAddress() {
	l.leased = false
	l.leaseCheck, l.router = time.Time{}, netip.Addr{}
	l.stack.SetAddr4([4]byte{})
	l.sockets.abort()
}

// lookAfterLease gets an address, extends its lease in time and finds the
// router.
func (l *Link) lookAfterLease(now time.Time) {
	if l.router.IsValid() {
		l.findRouter(now)
	}
	if now.Before(l.leaseCheck) {
		return
	}
	l.leaseCheck = now.Add(leaseEvery)
	step, wait, _ := l.stack.DHCPv4Maintain()
	switch step {
	case dhcpv4.LeaseRestart:
		if l.leased {
			l.dropAddress()
			l.leaseCheck = now.Add(leaseEvery)
			l.set(Status{State: Joining, Network: l.Status().Network})
		}
		l.stack.DHCPv4Start(xnet.DHCPv4Config{})
	case dhcpv4.LeaseRenew, dhcpv4.LeaseRebind, dhcpv4.LeaseKeep:
		if !l.leased || wait > l.leaseWait {
			l.useLease()
		}
		l.leaseWait = wait
	}
}

// useLease sets what DHCP has told.
func (l *Link) useLease() {
	var r xnet.DHCPResults
	if err := l.stack.DHCPv4Results(&r); err != nil {
		return
	}
	if len(r.DNSServers) == 0 && r.Router.IsValid() {
		r.DNSServers = []netip.Addr{r.Router}
	}
	if l.stack.AssimilateDHCPResults(&r) != nil {
		return
	}
	first := !l.leased
	l.leased = true
	if !first {
		return
	}
	l.router, l.routerAsk = r.Router, time.Time{}
	if !r.Router.IsValid() {
		l.ready() // a network without a way out
	}
}

func (l *Link) findRouter(now time.Time) {
	if !l.routerAsk.IsZero() {
		if hw, err := l.stack.ResultResolveHardwareAddress6(l.router); err == nil {
			l.stack.SetGatewayHardwareAddr(hw)
			l.router = netip.Addr{}
			l.ready()
			return
		}
	}
	if now.Sub(l.routerAsk) >= routerEvery {
		l.stack.DiscardResolveHardwareAddress6(l.router)
		l.stack.StartResolveHardwareAddress6(l.router)
		l.routerAsk = now
	}
}

func (l *Link) ready() {
	l.set(Status{State: Joined, Network: l.Status().Network, Address: netip.AddrFrom4(l.stack.Addr4())})
}
