package engine

import (
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// dnsCache remembers which hostname produced which address, so that rules can
// match on names and so the SOCKS handshake can send a hostname instead of a
// bare address.
type dnsCache struct {
	mu  sync.RWMutex
	m   map[netip.Addr]dnsName
	max int
}

type dnsName struct {
	name    string
	expires time.Time
}

func newDNSCache(max int) *dnsCache {
	if max <= 0 {
		max = 8192
	}
	return &dnsCache{m: make(map[netip.Addr]dnsName, 256), max: max}
}

// minTTL and maxTTL clamp what a resolver tells us. A very short TTL would
// evict names before the connection that triggered the lookup even starts.
const (
	minTTL = 2 * time.Minute
	maxTTL = 6 * time.Hour
)

// observe parses a DNS response and records the address-to-name mappings it
// contains. Malformed messages are ignored.
func (c *dnsCache) observe(payload []byte) {
	var p dnsmessage.Parser
	header, err := p.Start(payload)
	if err != nil || !header.Response || header.RCode != dnsmessage.RCodeSuccess {
		return
	}
	q, err := p.Question()
	if err != nil {
		return
	}
	name := strings.TrimSuffix(strings.ToLower(q.Name.String()), ".")
	if name == "" {
		return
	}
	if err := p.SkipAllQuestions(); err != nil {
		return
	}
	now := time.Now()
	for {
		h, err := p.AnswerHeader()
		if err != nil {
			return
		}
		ttl := time.Duration(h.TTL) * time.Second
		if ttl < minTTL {
			ttl = minTTL
		} else if ttl > maxTTL {
			ttl = maxTTL
		}
		switch h.Type {
		case dnsmessage.TypeA:
			r, err := p.AResource()
			if err != nil {
				return
			}
			c.set(netip.AddrFrom4(r.A), name, now.Add(ttl))
		case dnsmessage.TypeAAAA:
			r, err := p.AAAAResource()
			if err != nil {
				return
			}
			c.set(netip.AddrFrom16(r.AAAA).Unmap(), name, now.Add(ttl))
		default:
			if err := p.SkipAnswer(); err != nil {
				return
			}
		}
	}
}

func (c *dnsCache) set(ip netip.Addr, name string, expires time.Time) {
	ip = ip.Unmap()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		c.evictLocked()
	}
	// Keep the most recent name for an address: CDN addresses are reused
	// across hostnames and the latest lookup is the one in play.
	c.m[ip] = dnsName{name: name, expires: expires}
}

// evictLocked drops expired entries, and if that frees nothing, clears the
// cache rather than growing without bound.
func (c *dnsCache) evictLocked() {
	now := time.Now()
	for ip, n := range c.m {
		if now.After(n.expires) {
			delete(c.m, ip)
		}
	}
	if len(c.m) >= c.max {
		c.m = make(map[netip.Addr]dnsName, c.max/2)
	}
}

// lookup returns the hostname last associated with ip, or "".
func (c *dnsCache) lookup(ip netip.Addr) string {
	ip = ip.Unmap()
	c.mu.RLock()
	n, ok := c.m[ip]
	c.mu.RUnlock()
	if !ok || time.Now().After(n.expires) {
		return ""
	}
	return n.name
}

func (c *dnsCache) len() int {
	c.mu.RLock()
	n := len(c.m)
	c.mu.RUnlock()
	return n
}
