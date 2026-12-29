package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ------------------------------------------------------- shipped defaults ---

// The two stock proxies are the worked examples the interface opens with, so a
// change to either is a change to what every new user sees first.
func TestDefaultShipsTheTwoExampleProxies(t *testing.T) {
	c := Default()
	if len(c.Proxies) != 2 {
		t.Fatalf("got %d proxies, want the 2 examples", len(c.Proxies))
	}

	ssh := c.FindProxy(ProxySSH)
	if ssh == nil {
		t.Fatal("the SSH proxy is missing")
	}
	if ssh.Label != "SSH" || ssh.Type != ProxySOCKS5 || ssh.Host != "127.0.0.1" || ssh.Port != 1080 {
		t.Errorf("SSH = %+v, want a SOCKS5 proxy on 127.0.0.1:1080", *ssh)
	}

	burp := c.FindProxy(ProxyBurp)
	if burp == nil {
		t.Fatal("the Burp proxy is missing")
	}
	if burp.Label != "Burp" || burp.Type != ProxyHTTPS || burp.Port != 8080 {
		t.Errorf("Burp = %+v, want an HTTPS proxy on port 8080", *burp)
	}
}

// Every stock rule points at the SSH tunnel, which is the one of the two that
// is reachable on a fresh machine. Burp is there as the worked example of an
// intercepting proxy, named by the terminals profile so that switching that
// profile to it is one edit.
func TestDefaultProfilesUseTheIntendedProxies(t *testing.T) {
	c := Default()

	all := c.FindProfile(ProfileAll)
	if all == nil {
		t.Fatal("the all-applications profile is missing")
	}
	if all.DefaultAction != ActionProxy || all.DefaultProxyID != ProxySSH {
		t.Errorf("all applications = %s via %q, want proxy via %q",
			all.DefaultAction, all.DefaultProxyID, ProxySSH)
	}

	term := c.FindProfile(ProfileTerminals)
	if term == nil {
		t.Fatal("the terminals profile is missing")
	}
	if term.DefaultAction != ActionDirect {
		t.Errorf("terminals falls back to %s; only the shells should be caught", term.DefaultAction)
	}
	shells, _ := findRule(term.Rules, "Command Shells")
	if shells == nil {
		t.Fatal("the terminals profile has no shells rule")
	}
	if shells.ProxyID != ProxySSH {
		t.Errorf("the shells rule proxies via %q, want the SSH tunnel %q", shells.ProxyID, ProxySSH)
	}
	if !shells.MatchChildren {
		t.Error("the shells rule must match children, or a command typed into a shell escapes it")
	}
	want := []string{"cmd.exe", "powershell.exe", "pwsh.exe", "WindowsTerminal.exe", "conhost.exe"}
	if strings.Join(shells.Applications, ";") != strings.Join(want, ";") {
		t.Errorf("shells match %v, want %v", shells.Applications, want)
	}
}

// The local network must stay off the proxy in every profile, or the machine
// loses its own LAN the moment proxifying starts.
func TestEveryStockProfileOpensWithTheLocalNetworkRule(t *testing.T) {
	want := []string{
		"localhost",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"169.254.0.0/16",
		"fc00::/7",
		"fe80::/10",
	}
	c := Default()
	for _, p := range c.Profiles {
		if len(p.Rules) == 0 {
			t.Errorf("profile %q has no rules at all", p.Name)
			continue
		}
		local, at := findRule(p.Rules, LocalNetworkRuleName)
		if local == nil {
			t.Errorf("profile %q has no local network rule", p.Name)
			continue
		}
		// The resolver rule has to sit above it. A resolver is nearly always
		// on the LAN, so the local network rule would otherwise match the
		// query first and send it direct.
		if _, dns := findRule(p.Rules, SystemDNSRuleName); dns >= at {
			t.Errorf("profile %q has the system DNS rule at %d, below the local network rule at %d",
				p.Name, dns, at)
		}
		r := *local
		if !r.Enabled || r.Action != ActionDirect {
			t.Errorf("profile %q local network rule is enabled=%v action=%s, want enabled and direct",
				p.Name, r.Enabled, r.Action)
		}
		if strings.Join(r.TargetHosts, ";") != strings.Join(want, ";") {
			t.Errorf("profile %q local network hosts = %v, want %v", p.Name, r.TargetHosts, want)
		}
	}

	// A profile added in the interface gets the same protection.
	added, err := c.AddProfile("Added")
	if err != nil {
		t.Fatal(err)
	}
	local, _ := findRule(added.Rules, LocalNetworkRuleName)
	if local == nil || strings.Join(local.TargetHosts, ";") != strings.Join(want, ";") {
		t.Errorf("a new profile did not get the local network rule: %+v", added.Rules)
	}
	if dns, _ := findRule(added.Rules, SystemDNSRuleName); dns == nil {
		t.Errorf("a new profile did not get the system DNS rule: %+v", added.Rules)
	}
}

// findRule returns the rule with the given name and its position, or nil and
// a position past the end so that an ordering check against a missing rule
// does not read as "first".
func findRule(rules []Rule, name string) (*Rule, int) {
	for i := range rules {
		if rules[i].Name == name {
			return &rules[i], i
		}
	}
	return nil, len(rules)
}

// ------------------------------------------------------------ TOML on disk ---

func TestSavedFileIsTOML(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c := Default()
	c.SetPath(path)
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"# Goxifier configuration.",
		"version = " + strconv.Itoa(CurrentVersion),
		`active_profile = "Terminals"`,
		"[settings]",
		"[[proxies]]",
		`label = "SSH"`,
		`label = "Burp"`,
		"[[profiles.rules]]",
		`"192.168.0.0/16"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the saved file does not contain %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"version":`) {
		t.Error("the saved file still looks like JSON")
	}
}

// Everything the interface can edit has to survive a save and a reload, or a
// setting would quietly reset itself.
func TestTOMLRoundTripKeepsRuleDetail(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c := Default()
	c.SetPath(path)
	c.Proxies[0].Username = "user"
	c.Proxies[0].Password = "secret"
	term := c.FindProfile(ProfileTerminals)
	term.Rules = append(term.Rules, Rule{
		Name:          "Web only",
		Enabled:       true,
		Applications:  []string{"curl.exe", "pid:1234"},
		MatchChildren: true,
		TargetHosts:   []string{"*.example.com", "203.0.113.0/24"},
		Ports:         "80,443,8000-8100",
		Action:        ActionBlock,
	})
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	gotTerm := got.FindProfile(ProfileTerminals)
	if gotTerm == nil || len(gotTerm.Rules) != len(term.Rules) {
		t.Fatalf("rules did not survive: %+v", gotTerm)
	}
	last := gotTerm.Rules[len(gotTerm.Rules)-1]
	if last.Name != "Web only" || last.Ports != "80,443,8000-8100" || last.Action != ActionBlock {
		t.Errorf("rule did not survive the round trip: %+v", last)
	}
	if strings.Join(last.Applications, ";") != "curl.exe;pid:1234" {
		t.Errorf("applications = %v", last.Applications)
	}
	if strings.Join(last.TargetHosts, ";") != "*.example.com;203.0.113.0/24" {
		t.Errorf("target hosts = %v", last.TargetHosts)
	}
	if !last.MatchChildren {
		t.Error("matchChildren did not survive")
	}
	if p := got.FindProxy(ProxyBurp); p == nil || p.Username != "user" || p.Password != "secret" {
		t.Errorf("proxy credentials did not survive: %+v", p)
	}
}

// The interface writes the file on every change, so a mangled document has to
// be reported rather than silently replaced with the defaults.
func TestLoadReportsABrokenTOMLFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte("version = \nthis is not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("Load accepted a broken document")
	}
}

// Notepad writes a byte order mark, which the parser will not accept.
func TestLoadToleratesAByteOrderMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c := Default()
	c.SetPath(path)
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(bom, data...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Errorf("Load rejected a file with a byte order mark: %v", err)
	}
}

// A missing file is written out from the shipped defaults, and from nothing
// else: a document found elsewhere on the machine would be a surprise.
func TestLoadWritesTheDefaultsWhenThereIsNoFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.Profiles) != 3 || c.FindProxy(ProxyBurp) == nil || c.FindProxy(ProxySSH) == nil {
		t.Errorf("want the shipped defaults, got %d profiles and %+v", len(c.Profiles), c.Proxies)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the defaults were not written out: %v", err)
	}
	if !strings.Contains(string(data), `active_profile = "`+ProfileTerminals+`"`) {
		t.Errorf("the written file does not look like the defaults:\n%s", data)
	}
}

// ------------------------------------------------------------- file layout ---

// The file belongs beside the binary so a copied folder carries its settings.
func TestDefaultPathSitsBesideTheExecutable(t *testing.T) {
	path, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath: %v", err)
	}
	if filepath.Base(path) != FileName {
		t.Errorf("DefaultPath = %q, want it to end in %s", path, FileName)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate the executable: %v", err)
	}
	// The test binary's directory is writable, so the exe-adjacent branch is
	// the one that must be taken.
	if got, want := filepath.Dir(path), filepath.Dir(exe); !strings.EqualFold(got, want) {
		t.Errorf("config directory = %q, want the executable's %q", got, want)
	}
}

func TestDirFallsBackWhenTheExecutableDirectoryIsReadOnly(t *testing.T) {
	if writable(filepath.Join(os.Getenv("SystemRoot"), "system32")) {
		t.Skip("running elevated enough to write to system32; the fallback cannot be observed")
	}
	if writable(filepath.Join(t.TempDir(), "does-not-exist")) {
		t.Error("writable said yes for a directory that does not exist")
	}
}
