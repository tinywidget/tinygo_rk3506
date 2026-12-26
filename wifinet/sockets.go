// SPDX-License-Identifier: GPL-2.0-only

package wifinet

import (
	"net/netip"
	"sync"

	"github.com/soypat/lneto/dns"
	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/udp"
	"github.com/soypat/lneto/x/xnet"
)

// sockets is what TinyGo's net package wants of a network device.
type sockets struct {
	*xnet.StackBerkeley
	link     *Link
	blocking xnet.StackBlocking
	pool     *pool
	lookup   chan struct{} // holds one per lookup going on
}

func newSockets(l *Link, t tcp.Pool, u udp.Pool) *sockets {
	s := &sockets{link: l, blocking: l.stack.StackBlocking(pause), pool: &pool{Pool: t}, lookup: make(chan struct{}, lookups)}
	g := s.blocking.StackGo(xnet.StackGoConfig{TCPPool: s.pool, UDPPool: u, TCPDialTimeout: dialTime, TCPDialRetries: dialTries})
	s.StackBerkeley = xnet.NewBerkeleyStack(g.Socket, nil)
	return s
}

// pool remembers the connections, to end them when the network is gone.
type pool struct {
	tcp.Pool
	mu   sync.Mutex
	seen []*tcp.Conn // at most as many as the pool has
}

func (p *pool) GetTCP(local, remote netip.AddrPort, active bool) (*tcp.Conn, any, error) {
	c, data, err := p.Pool.GetTCP(local, remote, active)
	if err != nil {
		return c, data, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.seen {
		if s == c {
			return c, data, nil
		}
	}
	p.seen = append(p.seen, c)
	return c, data, nil
}

// abort ends all TCP connections.
func (s *sockets) abort() {
	s.pool.mu.Lock()
	seen := s.pool.seen
	s.pool.seen = nil
	s.pool.mu.Unlock()
	for _, c := range seen {
		c.Abort()
	}
}

// Addr returns our address.
func (s *sockets) Addr() (netip.Addr, error) {
	if st := s.link.Status(); st.State == Joined {
		return st.Address, nil
	}
	return netip.Addr{}, ErrNotJoined
}

// GetHostByName returns the IPv4 address for a name.
func (s *sockets) GetHostByName(name string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(name); err == nil {
		return a, nil
	}
	var n dns.Name
	err := n.Parse(name)
	if err != nil {
		return netip.Addr{}, err
	}
	s.lookup <- struct{}{}
	defer func() { <-s.lookup }()
	for range lookupTries {
		if _, err := s.Addr(); err != nil {
			return netip.Addr{}, err
		}
		var found [4]netip.Addr
		count, e := s.blocking.DoLookupIP(found[:], n, lookupTime)
		for _, a := range found[:count] {
			if a.Is4() {
				return a, nil
			}
		}
		if err = e; err == nil {
			err = ErrNoHost
		}
	}
	return netip.Addr{}, err
}

// Connect starts a connection, or sets where a UDP socket sends to.
func (s *sockets) Connect(fd int, host string, to netip.AddrPort) error {
	if _, err := s.Addr(); err != nil {
		return err
	}
	return s.StackBerkeley.Connect(fd, host, to)
}
