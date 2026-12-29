package ui

import (
	"testing"

	"goxifier/internal/config"
)

// Authentication and the user agent belong to HTTP CONNECT. Saving them on a
// SOCKS proxy would put settings in the file that nothing acts on.
func TestAuthAndUserAgentAreKeptToHTTPProxies(t *testing.T) {
	a := newTestApp(t)
	m := newProxyModal(a, config.Proxy{
		ID: "p1", Type: config.ProxyHTTPS, Host: "proxy.corp.example", Port: 8080,
		Auth: config.ProxyAuthNegotiate, UserAgent: "Goxifier/1.0",
	}, 0)

	got, problem := m.collect()
	if problem != "" {
		t.Fatalf("collect: %s", problem)
	}
	if got.Auth != config.ProxyAuthNegotiate || got.UserAgent != "Goxifier/1.0" {
		t.Errorf("an HTTP proxy lost its settings: auth=%q agent=%q", got.Auth, got.UserAgent)
	}

	// Switch the protocol to SOCKS5 and the two fields go with it.
	m.kind.set(pickAt(t, config.ProxySOCKS5))
	got, problem = m.collect()
	if problem != "" {
		t.Fatalf("collect: %s", problem)
	}
	if got.Auth != config.ProxyAuthAuto || got.UserAgent != "" {
		t.Errorf("a SOCKS proxy kept auth=%q agent=%q, want neither", got.Auth, got.UserAgent)
	}
}

// The editor opens on whatever the proxy was saved with.
func TestTheEditorOpensOnTheSavedScheme(t *testing.T) {
	a := newTestApp(t)
	for _, want := range config.AllProxyAuths {
		m := newProxyModal(a, config.Proxy{
			ID: "p1", Type: config.ProxyHTTPS, Host: "h", Port: 8080, Auth: want,
		}, 0)
		if got := config.AllProxyAuths[m.auth.index]; got != want {
			t.Errorf("opened on %q, want %q", got, want)
		}
	}
}

// Every scheme needs its own sentence, since the difference between them is
// exactly the thing a reader is trying to work out.
func TestEveryAuthChoiceExplainsItself(t *testing.T) {
	a := newTestApp(t)
	m := newProxyModal(a, config.Proxy{ID: "p1", Type: config.ProxyHTTPS, Host: "h", Port: 8080}, 0)

	seen := map[string]bool{}
	for i, kind := range config.AllProxyAuths {
		m.auth.set(i)
		note := m.authNote()
		if note == "" {
			t.Errorf("%q has no explanation", kind)
			continue
		}
		if seen[note] {
			t.Errorf("%q reads the same as another choice", kind)
		}
		seen[note] = true
	}
}
