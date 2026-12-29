package config

import "goxifier/internal/publicip"

// The configuration Goxifier writes on a first run. It is a working setup for
// the two things the tool is usually reached for — a shell through an SSH
// tunnel, a browser through an intercepting proxy — rather than an empty file
// that has to be filled in before anything happens.

// Identifiers of the proxies shipped out of the box. They are referred to by
// id rather than by position because rules point at them, and a rule has to
// keep pointing at the same server when the list is reordered.
const (
	ProxyBurp = "proxy-2"
	ProxySSH  = "proxy-3"
)

// Names of the three profiles shipped out of the box.
const (
	ProfileAll       = "All Applications"
	ProfileTerminals = "Terminals"
	ProfileBrowsers  = "Web Browsers"
)

// Names of the rules the stock profiles are built from.
const (
	// SystemDNSRuleName covers the machine's own name resolution.
	SystemDNSRuleName = "System DNS (svchost)"
	// LocalNetworkRuleName keeps loopback and the LAN off the proxy.
	LocalNetworkRuleName = "Local Network"
)

// DefaultDNSServer is used when Settings.DNSServer is blank.
const DefaultDNSServer = "1.1.1.1:53"

// DefaultUserAgent is what a CONNECT request carries when a proxy names no
// other. A browser's is a better default than Goxifier's own name: the header
// reaches the proxy, and a proxy that filters or logs by user agent has no
// reason to treat this traffic as anything unusual.
const DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:153.0) Gecko/20100101 Firefox/153.0"

// privateRanges are treated as local network destinations by the stock rules.
var privateRanges = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"fc00::/7",
	"fe80::/10",
}

// terminalApps are the shells the stock terminal profile matches. conhost.exe
// is included because a console application launched from Explorer is hosted
// by it, and WindowsTerminal.exe because its tabs are its children.
var terminalApps = []string{
	"cmd.exe",
	"powershell.exe",
	"pwsh.exe",
	"WindowsTerminal.exe",
	"conhost.exe",
}

// browserApps are the executables the stock browser profile matches. Chromium
// browsers do their networking from a child process, but it runs from the same
// executable, so matching on the name covers it without needing MatchChildren.
var browserApps = []string{
	"firefox.exe",
	"chrome.exe",
	"msedge.exe",
	"opera.exe",
}

// localNetworkRule keeps loopback and LAN traffic off the proxy. Every stock
// profile opens with it, and so does every profile created in the interface.
func localNetworkRule() Rule {
	return Rule{
		Name:        LocalNetworkRuleName,
		Enabled:     true,
		TargetHosts: append([]string{"localhost"}, privateRanges...),
		Action:      ActionDirect,
	}
}

// systemDNSRule covers the lookup that precedes a proxied connection.
//
// Windows programs mostly do not resolve names themselves: curl and the rest
// call getaddrinfo, and the query leaves from svchost.exe on behalf of the
// caller. A rule naming the application therefore proxies its connections but
// not the lookups that found the addresses, and the names it asks for go out
// in the clear.
//
// It ships disabled, and its position is why. Turning it on sends every lookup
// on the machine through the proxy, including those of programs no profile
// covers, and name resolution then stops working whenever the proxy does. That
// is a trade worth offering but not one worth making on someone's behalf, so
// the rule is written out ready to switch on rather than switched on.
func systemDNSRule(proxyID string) Rule {
	return Rule{
		Name:         SystemDNSRuleName,
		Enabled:      false,
		Applications: []string{"svchost.exe"},
		Ports:        "53",
		Action:       ActionProxy,
		ProxyID:      proxyID,
	}
}

// Default is the configuration a first run writes out.
//
// Each profile opens with the resolver rule, then the local network rule, and
// the order matters: a resolver is nearly always on the LAN, so the local
// network rule would otherwise match a lookup first and send it direct.
func Default() *Config {
	return &Config{
		Version:       CurrentVersion,
		ActiveProfile: ProfileTerminals,
		Settings: Settings{
			ListenPort:      0,
			ResolveViaProxy: true,
			DNSServer:       DefaultDNSServer,
			SniffDNS:        true,
			BlockProxiedUDP: true,
			ExcludeLoopback: true,
			CloseExisting:   true,
			EnableIPv6:      true,
			LogConnections:  true,
			IPProvider:      publicip.DefaultID,
			StartMinimized:  false,
			AutoStartEngine: false,
		},
		Proxies: []Proxy{
			{ID: ProxyBurp, Label: "Burp", Type: ProxyHTTPS, Host: "192.168.1.85", Port: 8080},
			{ID: ProxySSH, Label: "SSH", Type: ProxySOCKS5, Host: "127.0.0.1", Port: 1080},
		},
		Profiles: []Profile{
			{
				// Everything through the tunnel except the local network.
				Name:           ProfileAll,
				DefaultAction:  ActionProxy,
				DefaultProxyID: ProxySSH,
				Rules: []Rule{
					systemDNSRule(ProxySSH),
					localNetworkRule(),
				},
			},
			{
				// Only the shells and what they launch; the rest of the
				// machine is left alone.
				Name:           ProfileTerminals,
				DefaultAction:  ActionDirect,
				DefaultProxyID: ProxyBurp,
				Rules: []Rule{
					systemDNSRule(ProxySSH),
					localNetworkRule(),
					{
						Name:          "Command Shells",
						Enabled:       true,
						Applications:  append([]string(nil), terminalApps...),
						MatchChildren: true,
						Action:        ActionProxy,
						ProxyID:       ProxySSH,
					},
				},
			},
			{
				Name:           ProfileBrowsers,
				DefaultAction:  ActionDirect,
				DefaultProxyID: ProxySSH,
				Rules: []Rule{
					systemDNSRule(ProxySSH),
					localNetworkRule(),
					{
						Name:         "Browsers",
						Enabled:      true,
						Applications: append([]string(nil), browserApps...),
						Action:       ActionProxy,
						ProxyID:      ProxySSH,
					},
				},
			},
		},
	}
}
