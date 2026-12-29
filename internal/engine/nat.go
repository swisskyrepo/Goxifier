package engine

import (
	"cmp"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// natEntry records everything known about one redirected flow. The engine
// looks it up twice per packet pair: on the way out to rewrite the
// destination, and on the way back to restore the original source.
type natEntry struct {
	key uint32
	// seq is the order the flow appeared in, assigned when the entry is put
	// into the table. The connection view is sorted by it: the table is a map,
	// and ranging over one gives a different order every time, which showed up
	// as the whole list reshuffling itself on every refresh. Creation time
	// cannot stand in for it, because two flows opened in the same tick of the
	// clock would still be free to swap places.
	seq     uint64
	isIPv6  bool
	srcIP   netip.Addr
	srcPort uint16
	dstIP   netip.Addr
	dstPort uint16

	pid     uint32
	app     string
	host    string // destination hostname when known
	proxyID string
	rule    string

	created  time.Time
	lastSeen atomic.Int64 // unix nanos
	// relayDone is set once the relay goroutine has finished, after which the
	// entry is eligible for a short grace period and then removal.
	relayDone atomic.Bool

	bytesUp   atomic.Int64
	bytesDown atomic.Int64

	// blocked and redirect describe what to do with further datagrams of a
	// UDP flow, so the decision is made once per flow rather than per packet.
	blocked  bool
	redirect bool
}

func (e *natEntry) touch() { e.lastSeen.Store(time.Now().UnixNano()) }

// targetString renders the destination for logs and the connection view,
// showing the hostname alongside the address when one is known.
func (e *natEntry) targetString() string {
	addr := netip.AddrPortFrom(e.dstIP, e.dstPort).String()
	if e.host != "" {
		return e.host + " [" + addr + "]"
	}
	return addr
}

// natKey combines the address family with the application's ephemeral port.
// The families are kept separate because Windows can hand out the same port
// number on IPv4 and IPv6 at the same time.
func natKey(isIPv6 bool, port uint16) uint32 {
	k := uint32(port)
	if isIPv6 {
		k |= 1 << 16
	}
	return k
}

type natTable struct {
	mu sync.RWMutex
	m  map[uint32]*natEntry
	// next is the sequence handed to the next entry put in. It carries on
	// across a reset: the numbers only have to be increasing, and continuing
	// to count costs nothing.
	next uint64
}

func newNATTable() *natTable {
	return &natTable{m: make(map[uint32]*natEntry, 256)}
}

func (t *natTable) get(key uint32) *natEntry {
	t.mu.RLock()
	e := t.m[key]
	t.mu.RUnlock()
	return e
}

func (t *natTable) put(e *natEntry) {
	e.created = time.Now()
	e.touch()
	t.mu.Lock()
	t.next++
	e.seq = t.next
	t.m[e.key] = e
	t.mu.Unlock()
}

func (t *natTable) delete(key uint32) {
	t.mu.Lock()
	delete(t.m, key)
	t.mu.Unlock()
}

// reset drops every mapping. The table describes one run of the engine: after
// a stop the redirector's port is gone and the entries can only misdirect the
// flows of the next run.
func (t *natTable) reset() {
	t.mu.Lock()
	t.m = make(map[uint32]*natEntry, 256)
	t.mu.Unlock()
}

// sweep removes entries that have gone quiet. Flows whose relay has already
// finished are held for grace so that lingering retransmissions and the final
// ACK still find their mapping; the rest are held for the longer idle window.
func (t *natTable) sweep(idle, grace time.Duration) int {
	now := time.Now().UnixNano()
	idleNanos := idle.Nanoseconds()
	graceNanos := grace.Nanoseconds()

	t.mu.Lock()
	defer t.mu.Unlock()
	removed := 0
	for k, e := range t.m {
		age := now - e.lastSeen.Load()
		limit := idleNanos
		if e.relayDone.Load() {
			limit = graceNanos
		}
		if age > limit {
			delete(t.m, k)
			removed++
		}
	}
	return removed
}

// snapshot returns the live flows in the order they appeared, for the GUI's
// connection view. The order is part of what it returns: a list that is read
// several times a second has to hold still, or a row cannot be followed from
// one refresh to the next.
func (t *natTable) snapshot() []*natEntry {
	t.mu.RLock()
	out := make([]*natEntry, 0, len(t.m))
	for _, e := range t.m {
		out = append(out, e)
	}
	t.mu.RUnlock()
	slices.SortFunc(out, func(a, b *natEntry) int {
		return cmp.Compare(a.seq, b.seq)
	})
	return out
}
