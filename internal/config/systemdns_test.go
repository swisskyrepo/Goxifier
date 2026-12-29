package config

import (
	"testing"
)

// The rule exists so that the lookup which precedes a proxied connection can
// be tunnelled too. It is off until someone asks for it, because switching it
// on routes every lookup on the machine.
func TestStockProfilesCarryTheSystemDNSRuleSwitchedOff(t *testing.T) {
	c := Default()
	for _, p := range c.Profiles {
		r, at := findRule(p.Rules, SystemDNSRuleName)
		if r == nil {
			t.Errorf("profile %q has no system DNS rule", p.Name)
			continue
		}
		if at != 0 {
			t.Errorf("profile %q has the system DNS rule at %d, want it first", p.Name, at)
		}
		if r.Enabled {
			t.Errorf("profile %q ships with the system DNS rule switched on", p.Name)
		}
		if r.Action != ActionProxy {
			t.Errorf("profile %q system DNS action = %s, want Proxy", p.Name, r.Action)
		}
		if r.Ports != "53" {
			t.Errorf("profile %q system DNS ports = %q, want 53", p.Name, r.Ports)
		}
		if len(r.Applications) != 1 || r.Applications[0] != "svchost.exe" {
			t.Errorf("profile %q system DNS applications = %v, want svchost.exe", p.Name, r.Applications)
		}
		// Switching it on has to send the query somewhere that exists, and to
		// the same server the rest of the profile uses.
		if c.FindProxy(r.ProxyID) == nil {
			t.Errorf("profile %q system DNS points at %q, which is not a configured proxy", p.Name, r.ProxyID)
		}
	}
}

// Switched on, it has to catch the resolver service and nothing else.
func TestSystemDNSRuleMatchesTheResolverOnly(t *testing.T) {
	r := systemDNSRule("proxy-1")
	r.Enabled = true
	m := Compile(&Profile{Rules: []Rule{r}, DefaultAction: ActionDirect})

	cases := []struct {
		name  string
		conn  ConnInfo
		match bool
	}{
		{"a lookup from the resolver service", ConnInfo{Exe: `C:\Windows\System32\svchost.exe`, Base: "svchost.exe", DstIP: addr("192.168.1.1"), DstPort: 53}, true},
		{"a lookup to a public resolver", ConnInfo{Exe: `C:\Windows\System32\svchost.exe`, Base: "svchost.exe", DstIP: addr("1.1.1.1"), DstPort: 53}, true},
		{"svchost doing anything else", ConnInfo{Exe: `C:\Windows\System32\svchost.exe`, Base: "svchost.exe", DstIP: addr("1.1.1.1"), DstPort: 443}, false},
		{"another program on port 53", ConnInfo{Exe: `C:\Tools\dig.exe`, Base: "dig.exe", DstIP: addr("1.1.1.1"), DstPort: 53}, false},
	}
	for _, c := range cases {
		ci := c.conn
		got := m.Match(&ci)
		if hit := got.Rule == SystemDNSRuleName; hit != c.match {
			t.Errorf("%s: matched=%v, want %v (got %+v)", c.name, hit, c.match, got)
		}
	}
}

// The rule is useless below the local network rule: a resolver is nearly
// always on the LAN, so that rule would match the query first.
func TestSystemDNSRuleSitsAboveTheLocalNetworkRule(t *testing.T) {
	for _, p := range Default().Profiles {
		// Switched on in a copy, since the point is where the rule sits rather
		// than what the shipped profile does with it.
		enabled := p
		enabled.Rules = append([]Rule(nil), p.Rules...)
		r, at := findRule(enabled.Rules, SystemDNSRuleName)
		if r == nil {
			t.Fatalf("profile %q has no system DNS rule", p.Name)
		}
		enabled.Rules[at].Enabled = true
		m := Compile(&enabled)

		ci := ConnInfo{Exe: `C:\Windows\System32\svchost.exe`, Base: "svchost.exe", DstIP: addr("192.168.1.1"), DstPort: 53}
		if got := m.Match(&ci); got.Rule != SystemDNSRuleName {
			t.Errorf("profile %q: a LAN lookup matched %q, so the DNS rule is in the wrong place",
				p.Name, got.Rule)
		}
	}
}
