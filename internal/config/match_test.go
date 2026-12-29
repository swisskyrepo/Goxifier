package config

import (
	"net/netip"
	"testing"
)

func addr(s string) netip.Addr {
	a, err := netip.ParseAddr(s)
	if err != nil {
		panic(err)
	}
	return a
}

func TestWildcardMatch(t *testing.T) {
	cases := []struct {
		pattern, s string
		want       bool
	}{
		{"firefox.exe", "firefox.exe", true},
		{"firefox.exe", "firefox.exe.bak", false},
		{"*.exe", "chrome.exe", true},
		{"*.exe", "chrome.dll", false},
		{"chrome*", "chrome.exe", true},
		{"*", "anything", true},
		{"*", "", true},
		{"c:\\tools\\*.exe", "c:\\tools\\curl.exe", true},
		{"c:\\tools\\*.exe", "c:\\other\\curl.exe", false},
		{"?url.exe", "curl.exe", true},
		{"?url.exe", "ccurl.exe", false},
		{"*.example.com", "www.example.com", true},
		{"*.example.com", "example.com", false},
		{"a*b*c", "axxbyyc", true},
		{"a*b*c", "axxbyy", false},
	}
	for _, c := range cases {
		if got := wildcardMatch(c.pattern, c.s); got != c.want {
			t.Errorf("wildcardMatch(%q, %q) = %v, want %v", c.pattern, c.s, got, c.want)
		}
	}
}

func TestParsePorts(t *testing.T) {
	ports := parsePorts("80,443, 8000-8100")
	cases := map[uint16]bool{79: false, 80: true, 443: true, 7999: false, 8000: true, 8050: true, 8100: true, 8101: false}
	for p, want := range cases {
		if got := matchPorts(ports, p); got != want {
			t.Errorf("port %d = %v, want %v", p, got, want)
		}
	}
	// An empty specification matches every port.
	if !matchPorts(parsePorts(""), 12345) {
		t.Error("empty port list should match any port")
	}
	// Reversed ranges are normalised.
	if !matchPorts(parsePorts("200-100"), 150) {
		t.Error("reversed range should still match")
	}
}

func TestRuleOrderingFirstMatchWins(t *testing.T) {
	p := &Profile{
		Rules: []Rule{
			{Name: "local", Enabled: true, TargetHosts: []string{"10.0.0.0/8"}, Action: ActionDirect},
			{Name: "block-smtp", Enabled: true, Ports: "25", Action: ActionBlock},
			{Name: "firefox", Enabled: true, Applications: []string{"firefox.exe"}, Action: ActionProxy, ProxyID: "p1"},
			{Name: "disabled", Enabled: false, Action: ActionBlock},
		},
		DefaultAction: ActionDirect,
	}
	m := Compile(p)

	got := m.Match(&ConnInfo{Base: "firefox.exe", DstIP: addr("10.1.2.3"), DstPort: 443})
	if got.Rule != "local" || got.Action != ActionDirect {
		t.Errorf("LAN address should hit the first rule, got %+v", got)
	}

	got = m.Match(&ConnInfo{Base: "firefox.exe", DstIP: addr("1.2.3.4"), DstPort: 25})
	if got.Rule != "block-smtp" || got.Action != ActionBlock {
		t.Errorf("port 25 should be blocked, got %+v", got)
	}

	got = m.Match(&ConnInfo{Base: "firefox.exe", DstIP: addr("1.2.3.4"), DstPort: 443})
	if got.Action != ActionProxy || got.ProxyID != "p1" {
		t.Errorf("firefox should be proxied, got %+v", got)
	}

	got = m.Match(&ConnInfo{Base: "chrome.exe", DstIP: addr("1.2.3.4"), DstPort: 443})
	if got.Action != ActionDirect || got.Rule != "Default" {
		t.Errorf("unmatched app should fall through to the default, got %+v", got)
	}
}

func TestDisabledRuleIsSkipped(t *testing.T) {
	m := Compile(&Profile{
		Rules:         []Rule{{Name: "off", Enabled: false, Action: ActionBlock}},
		DefaultAction: ActionDirect,
	})
	if got := m.Match(&ConnInfo{DstIP: addr("1.1.1.1"), DstPort: 80}); got.Action != ActionDirect {
		t.Errorf("a disabled rule must not match, got %+v", got)
	}
}

func TestMatchByPID(t *testing.T) {
	m := Compile(&Profile{
		Rules:         []Rule{{Name: "by-pid", Enabled: true, Applications: []string{"pid:4321"}, Action: ActionProxy, ProxyID: "p1"}},
		DefaultAction: ActionDirect,
	})
	if got := m.Match(&ConnInfo{PID: 4321, Base: "anything.exe", DstIP: addr("1.1.1.1"), DstPort: 80}); got.Action != ActionProxy {
		t.Errorf("pid rule should match pid 4321, got %+v", got)
	}
	if got := m.Match(&ConnInfo{PID: 1234, Base: "anything.exe", DstIP: addr("1.1.1.1"), DstPort: 80}); got.Action != ActionDirect {
		t.Errorf("pid rule should not match pid 1234, got %+v", got)
	}
}

func TestMatchChildProcesses(t *testing.T) {
	p := &Profile{
		Rules: []Rule{{
			Name:          "shells",
			Enabled:       true,
			Applications:  []string{"cmd.exe", "powershell.exe"},
			MatchChildren: true,
			Action:        ActionProxy,
			ProxyID:       "p1",
		}},
		DefaultAction: ActionDirect,
	}
	m := Compile(p)
	if !m.NeedsAncestors() {
		t.Fatal("a MatchChildren rule must request the ancestor chain")
	}

	// curl launched from cmd.exe.
	got := m.Match(&ConnInfo{
		PID: 900, Base: "curl.exe",
		AncestorPIDs:  []uint32{800, 700},
		AncestorNames: []string{"cmd.exe", "explorer.exe"},
		DstIP:         addr("1.1.1.1"), DstPort: 443,
	})
	if got.Action != ActionProxy {
		t.Errorf("a child of cmd.exe should be proxied, got %+v", got)
	}

	// The same binary launched from Explorer must not match.
	got = m.Match(&ConnInfo{
		PID: 901, Base: "curl.exe",
		AncestorPIDs:  []uint32{700},
		AncestorNames: []string{"explorer.exe"},
		DstIP:         addr("1.1.1.1"), DstPort: 443,
	})
	if got.Action != ActionDirect {
		t.Errorf("a child of explorer.exe should not be proxied, got %+v", got)
	}
}

func TestMatchChildrenOffIgnoresAncestors(t *testing.T) {
	m := Compile(&Profile{
		Rules:         []Rule{{Name: "shells", Enabled: true, Applications: []string{"cmd.exe"}, Action: ActionProxy, ProxyID: "p1"}},
		DefaultAction: ActionDirect,
	})
	if m.NeedsAncestors() {
		t.Error("no rule sets MatchChildren, so the ancestor walk should be skipped")
	}
	got := m.Match(&ConnInfo{
		Base:          "curl.exe",
		AncestorNames: []string{"cmd.exe"},
		DstIP:         addr("1.1.1.1"), DstPort: 443,
	})
	if got.Action != ActionDirect {
		t.Errorf("without MatchChildren the parent must be ignored, got %+v", got)
	}
}

func TestHostMatching(t *testing.T) {
	m := Compile(&Profile{
		Rules: []Rule{
			{Name: "cidr", Enabled: true, TargetHosts: []string{"192.168.0.0/16"}, Action: ActionDirect},
			{Name: "name", Enabled: true, TargetHosts: []string{"*.example.com"}, Action: ActionBlock},
			{Name: "exact", Enabled: true, TargetHosts: []string{"8.8.8.8"}, Action: ActionProxy, ProxyID: "p1"},
		},
		DefaultAction: ActionDirect,
	})

	if got := m.Match(&ConnInfo{DstIP: addr("192.168.5.5"), DstPort: 80}); got.Rule != "cidr" {
		t.Errorf("CIDR should match, got %+v", got)
	}
	if got := m.Match(&ConnInfo{DstIP: addr("1.2.3.4"), Host: "www.example.com", DstPort: 80}); got.Rule != "name" {
		t.Errorf("hostname wildcard should match, got %+v", got)
	}
	if got := m.Match(&ConnInfo{DstIP: addr("8.8.8.8"), DstPort: 53}); got.Rule != "exact" {
		t.Errorf("exact address should match, got %+v", got)
	}
	if got := m.Match(&ConnInfo{DstIP: addr("1.2.3.4"), DstPort: 80}); got.Rule != "Default" {
		t.Errorf("no rule should match, got %+v", got)
	}
}

// An IPv4 rule must still match a connection reported as an IPv4-mapped IPv6
// address, which is how Windows sometimes presents dual-stack sockets.
func TestIPv4MappedMatchesIPv4Rule(t *testing.T) {
	m := Compile(&Profile{
		Rules:         []Rule{{Name: "lan", Enabled: true, TargetHosts: []string{"10.0.0.0/8"}, Action: ActionBlock}},
		DefaultAction: ActionDirect,
	})
	mapped := netip.AddrFrom16(addr("10.1.2.3").As16())
	if got := m.Match(&ConnInfo{DstIP: mapped, DstPort: 80}); got.Rule != "lan" {
		t.Errorf("IPv4-mapped address should match an IPv4 CIDR rule, got %+v", got)
	}
}

func TestSemicolonSeparatedFieldIsSplit(t *testing.T) {
	m := Compile(&Profile{
		Rules:         []Rule{{Name: "multi", Enabled: true, Applications: []string{"cmd.exe; powershell.exe"}, Action: ActionBlock}},
		DefaultAction: ActionDirect,
	})
	for _, name := range []string{"cmd.exe", "powershell.exe"} {
		if got := m.Match(&ConnInfo{Base: name, DstIP: addr("1.1.1.1"), DstPort: 80}); got.Rule != "multi" {
			t.Errorf("%s should match the combined field, got %+v", name, got)
		}
	}
	if got := m.Match(&ConnInfo{Base: "notepad.exe", DstIP: addr("1.1.1.1"), DstPort: 80}); got.Rule != "Default" {
		t.Errorf("notepad should not match, got %+v", got)
	}
}

func TestDefaultProfilesAreCoherent(t *testing.T) {
	c := Default()
	for _, name := range []string{ProfileTerminals, ProfileAll, ProfileBrowsers} {
		p := c.FindProfile(name)
		if p == nil {
			t.Fatalf("stock profile %q is missing", name)
		}
		// Every proxy action must point at a proxy that exists.
		if p.DefaultAction == ActionProxy && c.FindProxy(p.DefaultProxyID) == nil {
			t.Errorf("profile %q defaults to a proxy that does not exist", name)
		}
		for _, r := range p.Rules {
			if r.Action == ActionProxy && c.FindProxy(r.ProxyID) == nil {
				t.Errorf("profile %q rule %q points at a proxy that does not exist", name, r.Name)
			}
		}
	}

	// The terminal profile should proxy a command run from PowerShell and
	// leave an unrelated application alone.
	m := Compile(c.FindProfile(ProfileTerminals))
	got := m.Match(&ConnInfo{
		PID: 10, Base: "curl.exe",
		AncestorNames: []string{"powershell.exe"},
		DstIP:         addr("93.184.216.34"), DstPort: 443,
	})
	if got.Action != ActionProxy {
		t.Errorf("curl under powershell should be proxied, got %+v", got)
	}
	got = m.Match(&ConnInfo{PID: 11, Base: "notepad.exe", DstIP: addr("93.184.216.34"), DstPort: 443})
	if got.Action != ActionDirect {
		t.Errorf("notepad should be direct in the terminals profile, got %+v", got)
	}

	// The all-applications profile proxies everything except the LAN.
	m = Compile(c.FindProfile(ProfileAll))
	if got := m.Match(&ConnInfo{Base: "notepad.exe", DstIP: addr("93.184.216.34"), DstPort: 443}); got.Action != ActionProxy {
		t.Errorf("the all-applications profile should proxy notepad, got %+v", got)
	}
	if got := m.Match(&ConnInfo{Base: "notepad.exe", DstIP: addr("192.168.1.1"), DstPort: 80}); got.Action != ActionDirect {
		t.Errorf("LAN traffic should stay direct, got %+v", got)
	}

	// The browser profile covers the mainstream browsers and nothing else.
	m = Compile(c.FindProfile(ProfileBrowsers))
	for _, browser := range []string{"firefox.exe", "chrome.exe", "msedge.exe", "opera.exe"} {
		got := m.Match(&ConnInfo{Base: browser, DstIP: addr("93.184.216.34"), DstPort: 443})
		if got.Action != ActionProxy {
			t.Errorf("%s should be proxied by the browser profile, got %+v", browser, got)
		}
	}
	if got := m.Match(&ConnInfo{Base: "notepad.exe", DstIP: addr("93.184.216.34"), DstPort: 443}); got.Action != ActionDirect {
		t.Errorf("notepad should be direct in the browser profile, got %+v", got)
	}
	// A Chromium browser does its networking from a child process running the
	// same executable, so name matching has to be enough on its own.
	got = m.Match(&ConnInfo{
		PID: 42, Base: "chrome.exe",
		AncestorNames: []string{"chrome.exe", "explorer.exe"},
		DstIP:         addr("93.184.216.34"), DstPort: 443,
	})
	if got.Action != ActionProxy {
		t.Errorf("a chrome child process should be proxied, got %+v", got)
	}
}
