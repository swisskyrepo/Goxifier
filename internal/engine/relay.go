package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"goxifier/internal/logx"
	"goxifier/internal/upstream"
)

// relayGrace is how long a finished flow's NAT entry is kept so that trailing
// segments still resolve to their original destination.
const relayGrace = 30 * time.Second

// runListener accepts the connections the divert layer redirects to us.
func (e *Engine) runListener(ln net.Listener) {
	defer e.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if e.stopping() {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			e.log.Errorf("redirector accept failed: %v", err)
			return
		}
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.handleRedirected(conn)
		}()
	}
}

// handleRedirected resolves an accepted connection back to the destination the
// application originally asked for, then tunnels it through the proxy the
// rules selected.
func (e *Engine) handleRedirected(client net.Conn) {
	e.conns.add(client)
	defer func() {
		e.conns.remove(client)
		client.Close()
	}()

	ta, ok := client.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return
	}
	peer, ok := netip.AddrFromSlice(ta.IP)
	if !ok {
		return
	}
	peer = peer.Unmap()
	port := uint16(ta.Port)

	// The divert layer encodes the original destination in the peer address
	// and the application's ephemeral port in the peer port.
	ent := e.nat.get(natKey(!peer.Is4(), port))
	if ent == nil || ent.dstIP.Unmap() != peer {
		e.log.Warnf("dropping redirected connection from %s: no matching flow (the engine may have just started)", ta)
		return
	}
	ent.touch()
	defer func() {
		ent.relayDone.Store(true)
		ent.touch()
	}()

	proxy := e.proxyByID(ent.proxyID)
	if proxy == nil {
		e.log.Errorf("%s -> %s: rule %q selects a proxy that no longer exists", ent.app, ent.targetString(), ent.rule)
		return
	}

	target := upstream.Target{IP: ent.dstIP, Port: ent.dstPort}
	// SOCKS4 has no field for a name, so sending one would only mean the
	// dialler had to decide what to do with it. The address is what that
	// protocol can carry and the address is always known here.
	if e.sendHostnames() && ent.host != "" && proxy.Type.SendsHostNames() {
		target.Host = ent.host
	}

	ctx, cancel := context.WithTimeout(context.Background(), upstream.DialTimeout)
	defer cancel()

	started := time.Now()
	server, err := upstream.Dial(ctx, proxy, target)
	if err != nil {
		e.stats.Failed.Add(1)
		e.log.Conn(logx.Record{
			App: ent.app, PID: ent.pid, Target: ent.targetString(),
			Rule: ent.rule, Action: "Proxy", Proxy: proxy.Display(),
			Text: "failed: " + err.Error(),
		})
		return
	}
	e.conns.add(server)
	defer func() {
		e.conns.remove(server)
		server.Close()
	}()

	e.stats.Established.Add(1)
	e.stats.Active.Add(1)
	defer e.stats.Active.Add(-1)

	e.log.Conn(logx.Record{
		App: ent.app, PID: ent.pid, Target: ent.targetString(),
		Rule: ent.rule, Action: "Proxy", Proxy: proxy.Display(),
		Text: "open",
	})

	up, down := e.pump(client, server, ent)

	e.log.Conn(logx.Record{
		App: ent.app, PID: ent.pid, Target: ent.targetString(),
		Rule: ent.rule, Action: "Proxy", Proxy: proxy.Display(),
		Text: "closed after " + time.Since(started).Round(time.Millisecond).String() +
			", sent " + humanBytes(up) + ", received " + humanBytes(down),
	})
}

// pump copies in both directions until either side closes, returning the bytes
// sent and received by the application.
func (e *Engine) pump(client, server net.Conn, ent *natEntry) (up, down int64) {
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		n, _ := io.Copy(server, client)
		up = n
		halfClose(server)
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(client, server)
		down = n
		halfClose(client)
	}()
	wg.Wait()

	ent.bytesUp.Add(up)
	ent.bytesDown.Add(down)
	e.stats.BytesUp.Add(up)
	e.stats.BytesDown.Add(down)
	return up, down
}

// halfClose shuts down the write side so the peer observes a clean EOF instead
// of waiting for the whole connection to drop.
func halfClose(c net.Conn) {
	type closeWriter interface{ CloseWrite() error }
	if cw, ok := c.(closeWriter); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), [...]string{"KB", "MB", "GB", "TB"}[exp])
}
