// SPDX-License-Identifier: GPL-2.0-only

package wifinet

import (
	"time"

	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/tcp/congestion"
)

const probeAfter = int64(time.Second)

// policy decides what a TCP connection sends when: CUBIC sends lost data
// again, and not more than the way there can take.
//
// Some servers accept a connection but don't want data for a moment, by a
// window of 0. lneto would then send one byte at once, to ask again. Servers
// drop that, and it would take a second until the byte is repeated. So this
// waits before asking, as RFC 9293 (3.8.6.1) says.
type policy struct {
	congestion.CUBIC
	clock  func() int64
	closed int64 // when the window was first seen closed, or 0
}

func newPolicy(clock func() int64) *policy {
	p := &policy{clock: clock}
	p.Configure(congestion.CUBICConfig{Nanotime: clock})
	return p
}

func (p *policy) Reset() {
	p.CUBIC.Reset()
	p.closed = 0
}

func (p *policy) PreTx(h *tcp.Handler, options tcp.Frame) (limit tcp.Size, from tcp.Value, again bool) {
	limit, from, again = p.CUBIC.PreTx(h, options)
	b := h.ControlBlock()
	if b.MaxInFlightData() != 0 || b.SendUNA() != b.SendNext() {
		p.closed = 0
		return limit, from, again
	}
	now := p.clock()
	if p.closed == 0 {
		p.closed = now
	}
	if now-p.closed < probeAfter {
		limit = 0
	}
	return limit, from, again
}
