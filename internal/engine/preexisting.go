package engine

import (
	"errors"
	"net/netip"

	"goxifier/internal/config"
	"goxifier/internal/winsys"
)

// closePreexisting aborts the connections that were already established when
// proxifying started and that the active profile says must be tunnelled.
//
// Redirection happens on the SYN: the engine rewrites the segment that opens a
// connection, and every later packet is matched against the flow that SYN
// created. A connection that was already open has no SYN left to rewrite, so
// its packets are passed straight through. That would be harmless if
// applications opened a connection per request, but they do not: every HTTP
// client keeps a connection alive and reuses it, so a shell that fetched a page
// before proxifying started goes on using the untunnelled connection afterwards
// and keeps reporting the same address. The same thing happens after a stop and
// start, because the connection opened while the engine was down survives it.
//
// Aborting those connections makes the application open new ones, and their
// SYNs are diverted normally.
func (e *Engine) closePreexisting(snap *snapshot) {
	flows := winsys.TCPFlows()
	skip := proxyProviderPIDs(flows, snap)
	accepted := listeningPorts(flows)

	var closed, unsupported, failed int
	for _, f := range flows {
		if f.State != winsys.TCPStateEstablished || f.PID == 0 || skip[f.PID] {
			continue
		}
		// A connection to a port this machine listens on was accepted, not
		// dialled. The engine only ever diverts outgoing handshakes, so no
		// rule could have applied to it and closing it would break a session
		// this profile was never going to move onto the proxy.
		if accepted[f.Local.Port()] {
			continue
		}
		remote := f.Remote.Addr().Unmap()
		if !remote.IsValid() || remote.IsUnspecified() {
			continue
		}
		meta, dec := e.decide(f.PID, remote, f.Remote.Port(), snap)
		if dec.Action != config.ActionProxy && dec.Action != config.ActionBlock {
			continue
		}
		switch err := winsys.CloseTCPFlow(f); {
		case err == nil:
			closed++
			e.logDecision(meta, dec, "closed: it was already open when proxifying started, so it was never tunnelled", nil)
		case errors.Is(err, winsys.ErrIPv6NotSupported):
			unsupported++
		default:
			failed++
			e.logDecision(meta, dec, "left open", err)
		}
	}

	if closed > 0 {
		e.log.Infof("Closed %d connection(s) that were open before proxifying started; the applications will reopen them through the proxy", closed)
	}
	if unsupported > 0 {
		e.log.Warnf("%d IPv6 connection(s) that a rule wants tunnelled were already open: Windows offers no way to abort one, so they keep flowing outside the proxy until the application closes them itself", unsupported)
	}
	if failed > 0 {
		e.log.Warnf("%d connection(s) that a rule wants tunnelled could not be closed and are still flowing outside the proxy", failed)
	}
}

// listeningPorts collects the local ports something on this machine accepts
// connections on.
func listeningPorts(flows []winsys.Flow) map[uint16]bool {
	ports := make(map[uint16]bool, 32)
	for _, f := range flows {
		if f.State == winsys.TCPStateListen {
			ports[f.Local.Port()] = true
		}
	}
	return ports
}

// proxyProviderPIDs finds the processes that serve a configured upstream proxy
// on this machine, which is how a local SOCKS forwarder such as "ssh -D" looks
// from here.
//
// Their own connections must be left alone even when a rule matches them: an
// SSH client started from a shell matches a shell rule through the parent
// chain, and closing its tunnel would take the proxy down with it.
func proxyProviderPIDs(flows []winsys.Flow, snap *snapshot) map[uint32]bool {
	if len(snap.proxyAddrs) == 0 {
		return nil
	}
	var pids map[uint32]bool
	for _, f := range flows {
		if f.PID == 0 || !servesProxy(f.Local, snap) {
			continue
		}
		if pids == nil {
			pids = make(map[uint32]bool, 2)
		}
		pids[f.PID] = true
	}
	return pids
}

// servesProxy reports whether a local endpoint is one of the configured
// upstream proxies. A listener on the wildcard address answers for every
// address it covers, so its port alone decides.
func servesProxy(local netip.AddrPort, snap *snapshot) bool {
	addr := local.Addr().Unmap()
	for p := range snap.proxyAddrs {
		if p.Port() != local.Port() {
			continue
		}
		if addr.IsUnspecified() || addr == p.Addr() {
			return true
		}
	}
	return false
}
