// Package config defines Goxifier's persisted settings: upstream proxies,
// proxification profiles and their ordered rules.
//
// The document is TOML, written by the interface and meant to be readable and
// hand editable between runs. This file holds the shape of it; defaults.go the
// configuration a first run writes, file.go the reading and writing, and
// profiles.go the edits the interface makes.
package config

import (
	"fmt"
	"sync"
)

// ProxyType identifies the wire protocol spoken to an upstream proxy.
type ProxyType string

const (
	ProxySOCKS5 ProxyType = "socks5"
	// ProxySOCKS4 is the original protocol: IPv4 destinations only, and no way
	// to send a host name for the proxy to resolve.
	ProxySOCKS4 ProxyType = "socks4"
	// ProxySOCKS4A is the extension that adds host names. It is a separate
	// choice rather than something inferred, because a plain SOCKS4 server
	// given a 4a request reads the marker address as the destination and
	// connects somewhere nobody asked for.
	ProxySOCKS4A ProxyType = "socks4a"
	ProxyHTTPS   ProxyType = "https"
)

// AllProxyTypes is every protocol a proxy can be saved as. The interface does
// not offer them as four choices: 4a is an extension of 4 rather than a
// protocol of its own, so it is picked as one, but what goes on the wire is
// different enough that the file names it plainly.
var AllProxyTypes = []ProxyType{ProxySOCKS5, ProxySOCKS4, ProxySOCKS4A, ProxyHTTPS}

func (t ProxyType) String() string {
	switch t {
	case ProxySOCKS5:
		return "SOCKS5"
	case ProxySOCKS4:
		return "SOCKS4"
	case ProxySOCKS4A:
		return "SOCKS4a"
	case ProxyHTTPS:
		return "HTTPS (CONNECT)"
	}
	return string(t)
}

// SendsHostNames reports whether the protocol can carry a host name for the
// proxy to resolve. SOCKS4 cannot, so a name known from DNS is of no use to it
// and the address has to be sent instead.
func (t ProxyType) SendsHostNames() bool {
	return t != ProxySOCKS4
}

// UsesPassword reports whether the protocol has anywhere to put one. Neither
// SOCKS4 dialect does: the only credential-shaped field they carry is the user
// id, which is for the server's identd check rather than for proving anything.
func (t ProxyType) UsesPassword() bool {
	switch t {
	case ProxySOCKS4, ProxySOCKS4A:
		return false
	}
	return true
}

// Action is what a rule does with a connection that matches it.
type Action string

const (
	ActionProxy  Action = "proxy"
	ActionDirect Action = "direct"
	ActionBlock  Action = "block"
)

// AllActions is the order the actions appear in the interface.
var AllActions = []Action{ActionProxy, ActionDirect, ActionBlock}

func (a Action) String() string {
	switch a {
	case ActionProxy:
		return "Proxy"
	case ActionDirect:
		return "Direct"
	case ActionBlock:
		return "Block"
	}
	return string(a)
}

// ProxyAuth selects how Goxifier authenticates to an HTTP CONNECT proxy. It
// has no meaning for the SOCKS protocols, which have their own arrangements:
// SOCKS5 has one authentication exchange and SOCKS4 has none at all.
type ProxyAuth string

const (
	// ProxyAuthAuto sends Basic when credentials are configured, and answers a
	// challenge with the strongest scheme the proxy offers and this build can
	// speak. It is the zero value, so a file that says nothing behaves as
	// every earlier one did.
	ProxyAuthAuto ProxyAuth = ""
	// ProxyAuthBasic is the user name and password, base64 encoded. It is sent
	// before being asked for, which saves a round trip and is why a proxy that
	// wants nothing still sees the credentials.
	ProxyAuthBasic ProxyAuth = "basic"
	// ProxyAuthNTLM is the challenge and response exchange, carried out by
	// Windows rather than reimplemented here.
	ProxyAuthNTLM ProxyAuth = "ntlm"
	// ProxyAuthKerberos demands a ticket. It fails rather than falling back,
	// which is the point of choosing it over Negotiate.
	ProxyAuthKerberos ProxyAuth = "kerberos"
	// ProxyAuthNegotiate asks for Kerberos and settles for NTLM.
	ProxyAuthNegotiate ProxyAuth = "negotiate"
)

// AllProxyAuths is the order the choices appear in the interface.
var AllProxyAuths = []ProxyAuth{
	ProxyAuthAuto, ProxyAuthBasic, ProxyAuthNegotiate, ProxyAuthKerberos, ProxyAuthNTLM,
}

func (a ProxyAuth) String() string {
	switch a {
	case ProxyAuthAuto:
		return "Automatic"
	case ProxyAuthBasic:
		return "Basic"
	case ProxyAuthNTLM:
		return "NTLM"
	case ProxyAuthKerberos:
		return "Kerberos"
	case ProxyAuthNegotiate:
		return "Negotiate"
	}
	return string(a)
}

// UsesWindowsAuth reports whether the choice is carried out by Windows against
// the account the user is logged in as, unless credentials say otherwise.
func (a ProxyAuth) UsesWindowsAuth() bool {
	switch a {
	case ProxyAuthNTLM, ProxyAuthKerberos, ProxyAuthNegotiate:
		return true
	}
	return false
}

// Proxy is one upstream server.
type Proxy struct {
	ID       string    `toml:"id"`
	Label    string    `toml:"label"`
	Type     ProxyType `toml:"type"`
	Host     string    `toml:"host"`
	Port     int       `toml:"port"`
	Username string    `toml:"username,omitempty"`
	Password string    `toml:"password,omitempty"`
	// Auth applies to HTTP CONNECT proxies only.
	Auth ProxyAuth `toml:"auth,omitempty"`
	// UserAgent is sent on the CONNECT request, DefaultUserAgent when it is
	// empty. It reaches the proxy and nothing else: the tunnel that follows is
	// opaque bytes, so this does not change what the proxied application
	// sends.
	UserAgent string `toml:"user_agent,omitempty"`
}

// Address returns the host:port dial string for the proxy.
func (p *Proxy) Address() string {
	return fmt.Sprintf("%s:%d", p.Host, p.Port)
}

// Display is the human-readable name shown in lists and the log.
func (p *Proxy) Display() string {
	if p.Label != "" {
		return fmt.Sprintf("%s (%s %s)", p.Label, p.Type, p.Address())
	}
	return fmt.Sprintf("%s %s", p.Type, p.Address())
}

// Rule is one row of a profile's ordered rule list. A connection matches only
// when the application, the target host and the target port all match.
type Rule struct {
	Name    string `toml:"name"`
	Enabled bool   `toml:"enabled"`

	// Applications holds semicolon-free entries, each either a wildcard
	// pattern matched against the executable name and full path
	// ("firefox.exe", "C:\\Tools\\*.exe"), or "pid:1234" for an exact
	// process id. An empty list matches every application.
	Applications []string `toml:"applications"`

	// MatchChildren extends an application match to every descendant
	// process, so commands launched from a matched shell are covered too.
	MatchChildren bool `toml:"match_children"`

	// TargetHosts holds wildcard patterns matched against the destination IP
	// and, when the name is known from DNS, the destination hostname. CIDR
	// notation ("10.0.0.0/8") is matched as a subnet. Empty matches any host.
	TargetHosts []string `toml:"target_hosts"`

	// Ports is a comma separated list of ports and ranges ("80,443,8000-8100").
	// Empty matches any port.
	Ports string `toml:"ports"`

	Action  Action `toml:"action"`
	ProxyID string `toml:"proxy_id,omitempty"`
}

// Profile is a named, ordered rule list plus the fallback action Proxifier
// calls the "Default" rule.
type Profile struct {
	Name string `toml:"name"`
	// DefaultAction and DefaultProxyID are written before the rules because a
	// TOML array of tables swallows every key that follows it.
	DefaultAction  Action `toml:"default_action"`
	DefaultProxyID string `toml:"default_proxy_id,omitempty"`
	Rules          []Rule `toml:"rules"`
}

// Settings holds engine-wide options that are not per-profile.
type Settings struct {
	// ListenPort is the local redirector port. 0 picks a free port at startup.
	ListenPort int `toml:"listen_port"`
	// ResolveViaProxy redirects proxied applications' DNS queries to a local
	// resolver that forwards them over the proxy, so name lookups do not leak
	// onto the local network.
	ResolveViaProxy bool `toml:"resolve_via_proxy"`
	// DNSServer is the resolver those tunnelled queries are sent to. It is
	// reached through the proxy, so it must be reachable from the proxy's
	// side of the network.
	DNSServer string `toml:"dns_server"`
	// SniffDNS passively reads DNS replies so rules can match hostnames even
	// when ResolveViaProxy is off.
	SniffDNS bool `toml:"sniff_dns"`
	// BlockProxiedUDP drops non-DNS UDP sent by an application whose rule
	// says Proxy. SOCKS UDP relaying is not implemented, so without this a
	// browser could carry traffic over QUIC straight past the tunnel.
	// Blocking it makes those applications fall back to TCP.
	BlockProxiedUDP bool `toml:"block_proxied_udp"`
	// ExcludeLoopback keeps 127.0.0.0/8 and ::1 traffic off the proxy. Turning
	// this off will usually break the machine and is not recommended.
	ExcludeLoopback bool `toml:"exclude_loopback"`
	// CloseExisting aborts the connections that are already open when
	// proxifying starts and that a rule says must be tunnelled. Only a
	// connection's opening handshake can be diverted, so without this an
	// application that keeps connections alive between requests, which is all
	// of them, carries on using the ones it opened beforehand and appears to
	// ignore the proxy entirely.
	CloseExisting bool `toml:"close_existing_connections"`
	// EnableIPv6 diverts IPv6 traffic in addition to IPv4.
	EnableIPv6 bool `toml:"enable_ipv6"`
	// LogConnections records every decision in the live connection view.
	LogConnections bool `toml:"log_connections"`
	// IPProvider names the service the dashboard's address check asks first.
	// See internal/publicip for the catalogue; an unrecognised value falls
	// back to the default. The check tries the other services if this one
	// does not answer.
	IPProvider string `toml:"ip_provider"`
	// StartMinimized hides the main window to the tray on launch.
	StartMinimized bool `toml:"start_minimized"`
	// AutoStartEngine begins proxifying as soon as the app launches.
	AutoStartEngine bool `toml:"auto_start_engine"`
}

// CurrentVersion is stamped into every file written. Nothing reads it yet:
// this is the first release, so no document written by an earlier one exists
// and there is nothing to migrate from. It is there so that a later release
// which does change the shape of the file can tell what wrote the one it finds.
const CurrentVersion = 4

// Config is the whole persisted document.
//
// Field order is the order of the written file, and in TOML the plain keys
// have to come before the tables that follow them.
type Config struct {
	Version       int       `toml:"version"`
	ActiveProfile string    `toml:"active_profile"`
	Settings      Settings  `toml:"settings"`
	Proxies       []Proxy   `toml:"proxies"`
	Profiles      []Profile `toml:"profiles"`

	mu   sync.RWMutex
	path string
}
