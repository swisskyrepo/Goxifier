package engine

import (
	"net/netip"
	"testing"

	"goxifier/internal/config"
	"goxifier/internal/logx"
	"goxifier/internal/winsys"
)

// A local SOCKS forwarder such as "ssh -D" is usually started from a shell, so
// a shell rule matches it through its parent chain. Closing the connections it
// was already holding open would take down the tunnel the proxy is the near end
// of, so its own flows have to be spared.
func TestProxyProviderConnectionsAreSpared(t *testing.T) {
	e := New(logx.New(20))
	e.Apply(&config.Config{
		Proxies: []config.Proxy{{
			ID: "p1", Type: config.ProxySOCKS5, Host: "127.0.0.1", Port: 1080,
		}},
		Profiles: []config.Profile{{
			Name: "t", DefaultAction: config.ActionProxy, DefaultProxyID: "p1",
		}},
		ActiveProfile: "t",
	})
	snap := e.snap.Load()

	const (
		forwarder uint32 = 4321
		other     uint32 = 9999
	)
	flows := []winsys.Flow{
		// The forwarder listening on the proxy port, and the tunnel it holds
		// open to the far end.
		{Local: netip.MustParseAddrPort("0.0.0.0:1080"), PID: forwarder},
		{
			Local:  netip.MustParseAddrPort("192.168.0.20:55000"),
			Remote: netip.MustParseAddrPort("203.0.113.10:22"),
			State:  winsys.TCPStateEstablished, PID: forwarder,
		},
		{
			Local:  netip.MustParseAddrPort("192.168.0.20:55001"),
			Remote: netip.MustParseAddrPort("93.184.216.34:80"),
			State:  winsys.TCPStateEstablished, PID: other,
		},
	}

	skip := proxyProviderPIDs(flows, snap)
	if !skip[forwarder] {
		t.Error("the process serving the proxy was not spared")
	}
	if skip[other] {
		t.Error("an unrelated process was spared")
	}
}

// A proxy that lives on another machine has no local listener, so nothing on
// this one may be spared on its account.
func TestRemoteProxySparesNothing(t *testing.T) {
	e := New(logx.New(20))
	e.Apply(&config.Config{
		Proxies: []config.Proxy{{
			ID: "p1", Type: config.ProxyHTTPS, Host: "192.168.0.85", Port: 8081,
		}},
		Profiles:      []config.Profile{{Name: "t", DefaultAction: config.ActionDirect}},
		ActiveProfile: "t",
	})

	flows := []winsys.Flow{{
		Local:  netip.MustParseAddrPort("192.168.0.20:8081"),
		Remote: netip.MustParseAddrPort("93.184.216.34:80"),
		State:  winsys.TCPStateEstablished, PID: 1234,
	}}
	if skip := proxyProviderPIDs(flows, e.snap.Load()); skip[1234] {
		t.Error("a process that merely reuses the proxy's port number was spared")
	}
}
