package engine

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"goxifier/internal/config"
	"goxifier/internal/upstream"
)

const (
	dnsPort         = 53
	dnsQueryTimeout = 8 * time.Second
	// maxInFlightDNS bounds how many upstream lookups run at once, so a burst
	// of queries cannot open an unbounded number of proxy connections.
	maxInFlightDNS = 64
	maxDNSMessage  = 8192
)

// startDNSServer binds the local resolver that redirected UDP/53 traffic is
// pointed at. Queries are forwarded over TCP through the proxy, so an
// application's name lookups never reach the local network.
func (e *Engine) startDNSServer() error {
	pc, err := net.ListenUDP("udp", &net.UDPAddr{Port: 0})
	if err != nil {
		return fmt.Errorf("bind local DNS resolver: %w", err)
	}
	udpAddr, ok := pc.LocalAddr().(*net.UDPAddr)
	if !ok {
		pc.Close()
		return fmt.Errorf("local DNS resolver bound an unexpected address type %T", pc.LocalAddr())
	}
	e.dnsConn = pc
	e.dnsPort = uint16(udpAddr.Port)
	e.dnsSem = make(chan struct{}, maxInFlightDNS)

	e.wg.Add(1)
	go e.runDNSServer()
	return nil
}

func (e *Engine) runDNSServer() {
	defer e.wg.Done()
	buf := make([]byte, maxDNSMessage)
	for {
		n, from, err := e.dnsConn.ReadFromUDP(buf)
		if err != nil {
			if e.stopping() {
				return
			}
			e.log.Errorf("local DNS resolver read failed: %v", err)
			return
		}
		if n < 12 {
			continue // shorter than a DNS header
		}
		query := make([]byte, n)
		copy(query, buf[:n])

		select {
		case e.dnsSem <- struct{}{}:
		default:
			e.log.Warnf("dropping DNS query: %d lookups already in flight", maxInFlightDNS)
			continue
		}
		e.wg.Add(1)
		go func(q []byte, from *net.UDPAddr) {
			defer e.wg.Done()
			defer func() { <-e.dnsSem }()
			e.serveDNSQuery(q, from)
		}(query, from)
	}
}

// serveDNSQuery tunnels one query and writes the answer back to the
// application. The reply is addressed to the same peer the query appeared to
// come from, which the divert layer rewrites back into a reply from the DNS
// server the application originally chose.
func (e *Engine) serveDNSQuery(query []byte, from *net.UDPAddr) {
	peer, ok := netip.AddrFromSlice(from.IP)
	if !ok {
		return
	}
	peer = peer.Unmap()

	ent := e.udpNAT.get(natKey(!peer.Is4(), uint16(from.Port)))
	if ent == nil {
		return
	}
	ent.touch()

	proxy := e.proxyByID(ent.proxyID)
	if proxy == nil {
		e.log.Errorf("DNS query from %s: rule %q selects a proxy that no longer exists", ent.app, ent.rule)
		return
	}

	resp, err := e.tunnelDNS(query, proxy)
	if err != nil {
		e.stats.DNSFailed.Add(1)
		e.log.Warnf("DNS lookup for %s failed through %s: %v", ent.app, proxy.Display(), err)
		return
	}
	e.stats.DNSQueries.Add(1)
	e.dnsNames.observe(resp)

	if _, err := e.dnsConn.WriteToUDP(resp, from); err != nil && !e.stopping() {
		e.log.Warnf("could not return DNS answer to %s: %v", ent.app, err)
	}
}

// tunnelDNS performs one RFC 7766 DNS-over-TCP exchange through the proxy.
func (e *Engine) tunnelDNS(query []byte, proxy *config.Proxy) ([]byte, error) {
	server := e.dnsUpstream()
	host, portStr, err := net.SplitHostPort(server)
	if err != nil {
		return nil, fmt.Errorf("invalid upstream DNS server %q: %w", server, err)
	}
	var port uint16
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil || port == 0 {
		return nil, fmt.Errorf("invalid upstream DNS port in %q", server)
	}
	target := upstream.Target{Port: port}
	if ip, err := netip.ParseAddr(host); err == nil {
		target.IP = ip
	} else {
		target.Host = host
	}

	ctx, cancel := context.WithTimeout(context.Background(), dnsQueryTimeout)
	defer cancel()

	conn, err := upstream.Dial(ctx, proxy, target)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(dnsQueryTimeout))

	framed := make([]byte, 2+len(query))
	binary.BigEndian.PutUint16(framed[:2], uint16(len(query)))
	copy(framed[2:], query)
	if _, err := conn.Write(framed); err != nil {
		return nil, fmt.Errorf("send query: %w", err)
	}

	var lenBuf [2]byte
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return nil, fmt.Errorf("read answer length: %w", err)
	}
	n := int(binary.BigEndian.Uint16(lenBuf[:]))
	if n == 0 || n > maxDNSMessage {
		return nil, fmt.Errorf("answer length %d is out of range", n)
	}
	resp := make([]byte, n)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, fmt.Errorf("read answer: %w", err)
	}
	return resp, nil
}
