package config

import (
	"os"
	"path/filepath"
	"testing"

	"goxifier/internal/publicip"
)

func TestLoadCreatesDefaultWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.Profiles) != 3 {
		t.Errorf("got %d profiles, want the 3 stock ones", len(c.Profiles))
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("Load should have written the file: %v", err)
	}
}

func TestSaveAndReloadRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c := Default()
	c.SetPath(path)
	c.ActiveProfile = ProfileBrowsers
	c.Proxies[0].Host = "proxy.internal"
	c.Proxies[0].Port = 9050
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.ActiveProfile != ProfileBrowsers {
		t.Errorf("ActiveProfile = %q, want %q", got.ActiveProfile, ProfileBrowsers)
	}
	if p := got.FindProxy(ProxyBurp); p == nil || p.Host != "proxy.internal" || p.Port != 9050 {
		t.Errorf("proxy did not survive the round trip: %+v", p)
	}
	if !got.Settings.BlockProxiedUDP {
		t.Error("BlockProxiedUDP should have survived the round trip")
	}
}

// The file is meant to be hand editable, so a document with fields left out
// has to come back as something that works rather than as an error.
func TestNormalizeRepairsBrokenDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	broken := `
active_profile = "does not exist"

[[proxies]]
  host = "a"
  port = 1

[[proxies]]
  host = "b"
  port = 2

[[profiles]]
  name = "P"
`
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.ActiveProfile != "P" {
		t.Errorf("ActiveProfile = %q, want it repaired to the only profile", c.ActiveProfile)
	}
	if c.Active() == nil {
		t.Fatal("Active() returned nil after normalize")
	}
	if c.Active().DefaultAction != ActionDirect {
		t.Error("a missing default action should become Direct")
	}
	// Proxies with no id must be given distinct ones.
	if c.Proxies[0].ID == "" || c.Proxies[1].ID == "" || c.Proxies[0].ID == c.Proxies[1].ID {
		t.Errorf("proxy ids were not repaired: %q, %q", c.Proxies[0].ID, c.Proxies[1].ID)
	}
	if c.Proxies[0].Type != ProxySOCKS5 {
		t.Errorf("a missing proxy type should default to socks5, got %q", c.Proxies[0].Type)
	}
}

// A configuration written before the address service could be chosen, or hand
// edited to a name that no longer exists, must still produce a working check.
func TestNormalizeRepairsTheAddressProvider(t *testing.T) {
	for _, id := range []string{"", "nonesuch"} {
		c := Default()
		c.Settings.IPProvider = id
		c.normalize()
		if c.Settings.IPProvider != publicip.DefaultID {
			t.Errorf("IPProvider %q became %q, want the default %q",
				id, c.Settings.IPProvider, publicip.DefaultID)
		}
	}

	// A recognised choice is left alone.
	c := Default()
	c.Settings.IPProvider = "ipify"
	c.normalize()
	if c.Settings.IPProvider != "ipify" {
		t.Errorf("normalize overwrote a valid choice with %q", c.Settings.IPProvider)
	}
}

func TestDefaultAsksAmazon(t *testing.T) {
	if got := Default().Settings.IPProvider; got != publicip.DefaultID {
		t.Errorf("default IPProvider = %q, want %q", got, publicip.DefaultID)
	}
}

func TestProfileNames(t *testing.T) {
	c := &Config{Profiles: []Profile{
		{Name: "Terminals"}, {Name: "All applications"}, {Name: "Firefox"},
	}}
	got := c.ProfileNames()
	want := []string{"Terminals", "All applications", "Firefox"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("name %d = %q, want %q", i, got[i], want[i])
		}
	}
	if got := (&Config{}).ProfileNames(); len(got) != 0 {
		t.Errorf("empty config returned %v", got)
	}
}

// ------------------------------------------------------ profile management ---

func threeProfiles() *Config {
	return &Config{
		Version:       CurrentVersion,
		Profiles:      []Profile{{Name: "A"}, {Name: "B"}, {Name: "C"}},
		ActiveProfile: "B",
	}
}

func TestAddProfile(t *testing.T) {
	c := threeProfiles()
	p, err := c.AddProfile("  Work  ")
	if err != nil {
		t.Fatalf("AddProfile: %v", err)
	}
	if p.Name != "Work" {
		t.Errorf("name = %q, want it trimmed to Work", p.Name)
	}
	if len(c.Profiles) != 4 {
		t.Errorf("got %d profiles, want 4", len(c.Profiles))
	}
	// A new profile starts with the same scaffolding as the stock ones: the
	// resolver rule ready to switch on, then the local network kept direct.
	dns, dnsAt := findRule(p.Rules, SystemDNSRuleName)
	local, localAt := findRule(p.Rules, LocalNetworkRuleName)
	if dns == nil || local == nil || len(p.Rules) != 2 {
		t.Fatalf("new profile rules = %+v, want the DNS and local-network rules", p.Rules)
	}
	if dnsAt > localAt {
		t.Errorf("the DNS rule is below the local network rule, where it would never match")
	}
	if dns.Enabled {
		t.Error("the DNS rule is switched on, which routes every lookup on the machine")
	}
	if !local.Enabled || local.Action != ActionDirect {
		t.Errorf("local network rule = %+v, want it enabled and Direct", *local)
	}
	if p.DefaultAction != ActionDirect {
		t.Errorf("DefaultAction = %q, want Direct", p.DefaultAction)
	}
}

func TestAddProfileRejectsBadNames(t *testing.T) {
	c := threeProfiles()
	if _, err := c.AddProfile("   "); err == nil {
		t.Error("an empty name was accepted")
	}
	if _, err := c.AddProfile("b"); err == nil {
		t.Error("a name differing only in case was accepted as new")
	}
	if len(c.Profiles) != 3 {
		t.Errorf("a rejected add still changed the list: %d profiles", len(c.Profiles))
	}
}

func TestRenameProfileFollowsTheActiveSelection(t *testing.T) {
	c := threeProfiles()
	if err := c.RenameProfile("B", "Beta"); err != nil {
		t.Fatalf("RenameProfile: %v", err)
	}
	if c.Profiles[1].Name != "Beta" {
		t.Errorf("name = %q, want Beta", c.Profiles[1].Name)
	}
	if c.ActiveProfile != "Beta" {
		t.Errorf("ActiveProfile = %q, want it to follow the rename", c.ActiveProfile)
	}

	// Renaming a profile that is not active must leave the selection alone.
	if err := c.RenameProfile("A", "Alpha"); err != nil {
		t.Fatalf("RenameProfile: %v", err)
	}
	if c.ActiveProfile != "Beta" {
		t.Errorf("ActiveProfile = %q, want it unchanged", c.ActiveProfile)
	}
}

func TestRenameProfileAllowsACaseChange(t *testing.T) {
	c := threeProfiles()
	if err := c.RenameProfile("B", "b"); err != nil {
		t.Fatalf("changing only the capitalisation was rejected: %v", err)
	}
	if c.Profiles[1].Name != "b" || c.ActiveProfile != "b" {
		t.Errorf("case change did not apply: name=%q active=%q", c.Profiles[1].Name, c.ActiveProfile)
	}
}

func TestRenameProfileRejectsClashes(t *testing.T) {
	c := threeProfiles()
	if err := c.RenameProfile("A", "c"); err == nil {
		t.Error("renaming onto another profile's name was accepted")
	}
	if err := c.RenameProfile("A", ""); err == nil {
		t.Error("an empty name was accepted")
	}
	if err := c.RenameProfile("nope", "X"); err == nil {
		t.Error("renaming a profile that does not exist was accepted")
	}
	if c.Profiles[0].Name != "A" {
		t.Errorf("a rejected rename still changed the name to %q", c.Profiles[0].Name)
	}
}

func TestRemoveProfileHandsOverTheActiveSelection(t *testing.T) {
	c := threeProfiles()
	if err := c.RemoveProfile("B"); err != nil {
		t.Fatalf("RemoveProfile: %v", err)
	}
	if len(c.Profiles) != 2 {
		t.Fatalf("got %d profiles, want 2", len(c.Profiles))
	}
	if c.ActiveProfile != "A" {
		t.Errorf("ActiveProfile = %q, want the first remaining profile", c.ActiveProfile)
	}
	if c.Active() == nil {
		t.Error("Active() is nil after removing the selected profile")
	}
}

func TestRemoveProfileKeepsTheLastOne(t *testing.T) {
	c := &Config{Profiles: []Profile{{Name: "Only"}}, ActiveProfile: "Only"}
	if err := c.RemoveProfile("Only"); err == nil {
		t.Error("the last profile was removed, leaving nothing to enforce")
	}
	if len(c.Profiles) != 1 {
		t.Errorf("got %d profiles, want the one kept", len(c.Profiles))
	}
	if err := c.RemoveProfile("nope"); err == nil {
		t.Error("removing a profile that does not exist was accepted")
	}
}

func TestNextProxyIDAvoidsCollisions(t *testing.T) {
	c := &Config{Proxies: []Proxy{{ID: "proxy-1"}, {ID: "proxy-2"}}}
	if got := c.NextProxyID(); got != "proxy-3" {
		t.Errorf("NextProxyID = %q, want proxy-3", got)
	}
}

// A value the user set to false has to stay false. Nothing rewrites settings
// any more, and this is the test that would notice if something started to.
func TestAnExplicitFalseIsLeftAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	body := `
active_profile = "P"

[settings]
  block_proxied_udp = false
  close_existing_connections = false

[[profiles]]
  name = "P"
  default_action = "direct"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Settings.BlockProxiedUDP || c.Settings.CloseExisting {
		t.Errorf("a deliberate false was overwritten: %+v", c.Settings)
	}
}
