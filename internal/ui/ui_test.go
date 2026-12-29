package ui

import (
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"goxifier/internal/config"
	"goxifier/internal/engine"
	"goxifier/internal/logx"
)

func TestHumanBytes(t *testing.T) {
	cases := map[int64]string{
		0:          "0 B",
		1:          "1 B",
		1023:       "1023 B",
		1024:       "1.0 KB",
		1536:       "1.5 KB",
		1048576:    "1.0 MB",
		1073741824: "1.0 GB",
	}
	for in, want := range cases {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", in, got, want)
		}
	}
	// Very large values must not fall off the end of the unit table.
	if got := humanBytes(1 << 50); !strings.HasSuffix(got, "TB") {
		t.Errorf("humanBytes(2^50) = %q, want a TB value", got)
	}
}

func TestTruncate(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly-10", 10, "exactly-10"},
		{"this is far too long", 8, "this is…"},
		{"", 5, ""},
	}
	for _, c := range cases {
		got := truncate(c.in, c.n)
		if got != c.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
		if len([]rune(got)) > c.n && c.n > 0 {
			t.Errorf("truncate(%q, %d) returned %d runes", c.in, c.n, len([]rune(got)))
		}
	}
}

// Truncation counts runes, not bytes: a path with non-ASCII characters must
// not be cut mid-character.
func TestTruncateIsRuneSafe(t *testing.T) {
	got := truncate("café-très-long-name", 6)
	if len([]rune(got)) != 6 {
		t.Errorf("truncate returned %d runes, want 6", len([]rune(got)))
	}
	if !strings.HasPrefix(got, "café") {
		t.Errorf("truncate mangled the multi-byte characters: %q", got)
	}
}

func TestSummarise(t *testing.T) {
	if got := summarise(nil, "any application"); got != "any application" {
		t.Errorf("empty list = %q, want the placeholder", got)
	}
	if got := summarise([]string{"cmd.exe", "powershell.exe"}, "any"); got != "cmd.exe, powershell.exe" {
		t.Errorf("summarise = %q", got)
	}
}

func TestSplitField(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"cmd.exe", []string{"cmd.exe"}},
		{"cmd.exe; powershell.exe", []string{"cmd.exe", "powershell.exe"}},
		{" a ;; b ; ", []string{"a", "b"}},
	}
	for _, c := range cases {
		got := splitField(c.in)
		if len(got) != len(c.want) {
			t.Errorf("splitField(%q) = %v, want %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("splitField(%q)[%d] = %q, want %q", c.in, i, got[i], c.want[i])
			}
		}
	}
}

func TestShortErrKeepsMessagesReadable(t *testing.T) {
	// A wrapped error should surface its innermost, most specific part.
	err := fmt.Errorf("connect to proxy 127.0.0.1:1080: %w", errors.New("connection refused"))
	if got := shortErr(err); got != "connection refused" {
		t.Errorf("shortErr = %q, want the inner message", got)
	}
	// An unwrapped long message is clipped rather than allowed to overflow.
	long := errors.New(strings.Repeat("x", 200))
	got := shortErr(long)
	if len(got) > 75 {
		t.Errorf("shortErr returned %d characters, want it clipped", len(got))
	}
}

func TestItoa(t *testing.T) {
	for in, want := range map[int]string{0: "0", 7: "7", 42: "42", 1234567: "1234567"} {
		if got := itoa(in); got != want {
			t.Errorf("itoa(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestRuleSummaryDescribesAllThreeCriteria(t *testing.T) {
	empty := ruleSummary(config.Rule{})
	for _, want := range []string{"any application", "any host", "any port"} {
		if !strings.Contains(empty, want) {
			t.Errorf("summary of an empty rule = %q, missing %q", empty, want)
		}
	}

	full := ruleSummary(config.Rule{
		Applications:  []string{"cmd.exe"},
		MatchChildren: true,
		TargetHosts:   []string{"10.0.0.0/8"},
		Ports:         "80,443",
	})
	for _, want := range []string{"cmd.exe", "+ children", "10.0.0.0/8", "ports 80,443"} {
		if !strings.Contains(full, want) {
			t.Errorf("summary = %q, missing %q", full, want)
		}
	}

	// A rule with no application filter must not claim to match children.
	noApps := ruleSummary(config.Rule{MatchChildren: true})
	if strings.Contains(noApps, "children") {
		t.Errorf("summary = %q, should not mention children when no application is named", noApps)
	}
}

// ------------------------------------------------------------------- App ---

func testConfig() *config.Config {
	return &config.Config{
		Proxies: []config.Proxy{
			{ID: "p1", Label: "Home", Type: config.ProxySOCKS5, Host: "127.0.0.1", Port: 1080},
			{ID: "p2", Label: "", Type: config.ProxyHTTPS, Host: "proxy.corp", Port: 8080},
		},
		Profiles: []config.Profile{{
			Name: "Test",
			Rules: []config.Rule{
				{Name: "shells", Enabled: true, Action: config.ActionProxy, ProxyID: "p2"},
				{Name: "lan", Enabled: true, Action: config.ActionDirect},
			},
			DefaultAction: config.ActionDirect,
		}},
		ActiveProfile: "Test",
	}
}

// ------------------------------------------------------------ dashboard ---

func newTestApp(t *testing.T) *App {
	t.Helper()
	cfg := testConfig()
	cfg.SetPath(filepath.Join(t.TempDir(), "config.json"))
	return &App{
		cfg: cfg,
		th:  NewTheme(),
		lg:  logx.New(50),
		eng: engine.New(logx.New(50)),
	}
}

// exactGtx is a headless layout context of a fixed size.
func exactGtx(w, h int) layout.Context {
	return layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(w, h)),
	}
}

// looseGtx lets a widget report its natural height.
func looseGtx(w int) layout.Context {
	return layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(w, 10000)},
	}
}

// An editor left to itself sizes to the text inside it, which leaves stacked
// fields with boxes of different widths.
func TestFieldFillsTheWidthItIsGiven(t *testing.T) {
	th := NewTheme()
	cases := map[string]struct {
		text, hint string
	}{
		"empty":      {"", ""},
		"short hint": {"", "80,443"},
		"short text": {"a", "hint"},
		"long text":  {strings.Repeat("firefox.exe; ", 20), "hint"},
	}
	for name, c := range cases {
		var ed widget.Editor
		ed.SingleLine = true
		ed.SetText(c.text)
		dims := th.field(&ed, "Label", c.hint)(looseGtx(400))
		if dims.Size.X != 400 {
			t.Errorf("%s: field width = %d, want the full 400", name, dims.Size.X)
		}
	}
}

// Two fields sharing a line must between them use the whole row.
func TestTwoFieldsShareALineWithoutOverflowing(t *testing.T) {
	th := NewTheme()
	var hosts, ports widget.Editor
	hosts.SingleLine = true
	ports.SingleLine = true

	var widths []int
	record := func(w layout.Widget) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			d := w(gtx)
			widths = append(widths, d.Size.X)
			return d
		}
	}
	row := func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{}.Layout(gtx,
			layout.Flexed(2.2, record(th.field(&hosts, "Target hosts", "10.0.0.0/8"))),
			hspacer(12),
			layout.Flexed(1, record(th.field(&ports, "Target ports", "80,443"))),
		)
	}
	dims := row(exactGtx(600, 200))

	if len(widths) != 2 {
		t.Fatalf("expected two fields, got %d", len(widths))
	}
	if widths[0]+widths[1]+12 != dims.Size.X {
		t.Errorf("fields %d + %d + 12 gap = %d, want the row's %d",
			widths[0], widths[1], widths[0]+widths[1]+12, dims.Size.X)
	}
	if widths[0] <= widths[1] {
		t.Errorf("hosts got %d and ports %d; hosts should be the wider of the two", widths[0], widths[1])
	}
}

func TestEqualHeightRowGivesBothChildrenTheTallerHeight(t *testing.T) {
	// Two stubs of deliberately different natural height. Each records the
	// minimum height it was handed, so the drawing pass can be inspected.
	var leftSeen, rightSeen []int
	stub := func(natural int, seen *[]int) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			*seen = append(*seen, gtx.Constraints.Min.Y)
			h := natural
			if gtx.Constraints.Min.Y > h {
				h = gtx.Constraints.Min.Y
			}
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h)}
		}
	}

	gtx := exactGtx(900, 400)
	dims := equalHeightRow(16, 1, 1.35, stub(60, &leftSeen), stub(140, &rightSeen))(gtx)

	if dims.Size.Y != 140 {
		t.Errorf("row height = %d, want the taller child's 140", dims.Size.Y)
	}
	if dims.Size.X != 900 {
		t.Errorf("row width = %d, want the full 900", dims.Size.X)
	}
	// The last call to each stub is the drawing pass.
	if got := leftSeen[len(leftSeen)-1]; got != 140 {
		t.Errorf("the short card was drawn with a minimum height of %d, want 140", got)
	}
	if got := rightSeen[len(rightSeen)-1]; got != 140 {
		t.Errorf("the tall card was drawn with a minimum height of %d, want 140", got)
	}
	// The measuring pass must not impose a height, or nothing would ever grow.
	if leftSeen[0] != 0 || rightSeen[0] != 0 {
		t.Errorf("measuring pass imposed heights %d and %d, want 0", leftSeen[0], rightSeen[0])
	}
}

func TestEqualHeightRowSplitsTheWidthByWeight(t *testing.T) {
	var widths []int
	stub := func(gtx layout.Context) layout.Dimensions {
		widths = append(widths, gtx.Constraints.Max.X)
		return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 50)}
	}
	equalHeightRow(16, 1, 1.35, stub, stub)(exactGtx(900, 400))

	// Two measuring calls then two drawing calls; the pairs must agree.
	left, right := widths[0], widths[1]
	if left+right+16 != 900 {
		t.Errorf("widths %d + %d + 16 gap = %d, want 900", left, right, left+right+16)
	}
	if right <= left {
		t.Errorf("the heavier child got %d and the lighter %d; the weights are not applied", right, left)
	}
}

// Both dashboard cards must fill whatever height the row hands them, or
// equalising the row would have no visible effect.
func TestDashboardCardsFillTheHeightTheyAreGiven(t *testing.T) {
	a := newTestApp(t)
	cards := map[string]layout.Widget{
		"profile": a.profileCard(),
		"address": a.addressCard(),
	}
	for name, card := range cards {
		if got := card(exactGtx(420, 300)).Size.Y; got != 300 {
			t.Errorf("%s card reported height %d, want it to fill the 300 it was given", name, got)
		}
	}
}

// The address card is the one that grows, which is what makes the pair ragged
// in the first place.
func TestAddressCardGrowsWhenAStatusIsShown(t *testing.T) {
	a := newTestApp(t)
	base := a.addressCard()(looseGtx(420)).Size.Y

	a.mu.Lock()
	a.ipStatus = "Proxy check failed: connection refused"
	a.mu.Unlock()
	withStatus := a.addressCard()(looseGtx(420)).Size.Y

	if withStatus <= base {
		t.Errorf("card is %d high with a status and %d without; it should grow", withStatus, base)
	}
}

// The two together: with a status showing, the natural heights differ, and the
// row still reports a single height for both.
func TestDashboardPairStaysAlignedWhenTheAddressCardGrows(t *testing.T) {
	a := newTestApp(t)
	a.mu.Lock()
	a.ipStatus = "Both addresses match, so the proxy is not changing your exit point"
	a.mu.Unlock()

	profileH := a.profileCard()(looseGtx(380)).Size.Y
	addressH := a.addressCard()(looseGtx(500)).Size.Y
	if profileH == addressH {
		t.Skip("the two cards happen to be the same height, so this proves nothing")
	}

	tallest := profileH
	if addressH > tallest {
		tallest = addressH
	}
	got := equalHeightRow(16, 1, 1.35, a.profileCard(), a.addressCard())(exactGtx(900, 400)).Size.Y
	if got != tallest {
		t.Errorf("row height = %d, want the taller card's %d (profile %d, address %d)",
			got, tallest, profileH, addressH)
	}
}

// ------------------------------------------------- profile change refresh ---

// recordChecks captures address checks instead of making network requests, and
// returns the proxy each one was given.
func recordChecks(a *App) *[]string {
	var seen []string
	a.refreshAddresses = func(c addressCheck) {
		if c.proxy == nil {
			seen = append(seen, "<none>")
			return
		}
		seen = append(seen, c.proxy.ID)
	}
	return &seen
}

// A different profile can route through a different proxy, so the address
// comparison on the dashboard has to be taken again.
func TestChangingTheProfileRechecksTheAddress(t *testing.T) {
	a := newTestApp(t)
	a.cfg.Profiles = append(a.cfg.Profiles, config.Profile{
		Name:           "Other",
		DefaultAction:  config.ActionProxy,
		DefaultProxyID: "p1",
	})
	checks := recordChecks(a)

	a.activateProfile("Other")
	if a.cfg.ActiveProfile != "Other" {
		t.Fatalf("ActiveProfile = %q, want Other", a.cfg.ActiveProfile)
	}
	if len(*checks) != 1 {
		t.Fatalf("got %d address checks, want 1", len(*checks))
	}
	// The check must use the new profile's proxy, not the old one's.
	if (*checks)[0] != "p1" {
		t.Errorf("check used proxy %q, want p1 from the newly selected profile", (*checks)[0])
	}
}

// Re-selecting the profile that is already active changes nothing, so it must
// not fire a network check.
func TestReselectingTheSameProfileDoesNotRecheck(t *testing.T) {
	a := newTestApp(t)
	checks := recordChecks(a)

	a.activateProfile(a.cfg.ActiveProfile)
	if len(*checks) != 0 {
		t.Errorf("got %d address checks, want none", len(*checks))
	}
}

// The chooser is a six-way strip, wide enough to be worth checking that it
// still fits the narrowest content area the window allows (960 minus the
// 228 dp sidebar and the page insets).
func TestAddressProviderChooserFits(t *testing.T) {
	a := newTestApp(t)
	a.initSettings()

	w := a.th.segment(a.set.ipProvider)(looseGtx(660)).Size.X
	if w > 600 {
		t.Errorf("the address service chooser is %d wide, too wide for the narrowest page", w)
	}
	if a.set.ipProvider.index != 0 {
		t.Errorf("chooser starts at %d, want the default at 0", a.set.ipProvider.index)
	}
}

// The chosen address service has to reach the check, or the setting would look
// like it applied while every lookup still went to the default.
func TestTheChosenAddressServiceReachesTheCheck(t *testing.T) {
	a := newTestApp(t)
	a.cfg.Settings.IPProvider = "ipecho"

	var got []string
	a.refreshAddresses = func(c addressCheck) { got = append(got, c.provider) }

	a.checkAddresses()
	if len(got) != 1 || got[0] != "ipecho" {
		t.Errorf("check used provider %v, want [ipecho]", got)
	}
}

// The proxy is resolved on the interface goroutine and handed over, so the
// background check can never read the configuration while it is being edited.
func TestPrimaryProxyReturnsACopy(t *testing.T) {
	a := newTestApp(t)
	got := a.primaryProxy()
	if got == nil {
		t.Fatal("primaryProxy returned nil")
	}
	got.Host = "mutated"
	got.Port = 9999

	for _, p := range a.cfg.Proxies {
		if p.Host == "mutated" || p.Port == 9999 {
			t.Fatalf("primaryProxy handed out a pointer into the configuration: %+v", p)
		}
	}
}

func TestActionLabel(t *testing.T) {
	a := &App{cfg: testConfig()}

	if got := a.actionLabel(config.ActionDirect, ""); got != "Direct" {
		t.Errorf("Direct = %q", got)
	}
	if got := a.actionLabel(config.ActionBlock, ""); got != "Block" {
		t.Errorf("Block = %q", got)
	}
	if got := a.actionLabel(config.ActionProxy, "p1"); got != "Proxy · Home" {
		t.Errorf("named proxy = %q, want the label", got)
	}
	// A proxy with no label falls back to its address.
	if got := a.actionLabel(config.ActionProxy, "p2"); !strings.Contains(got, "proxy.corp:8080") {
		t.Errorf("unlabelled proxy = %q, want the address", got)
	}
	// A dangling reference must be visible rather than silently blank.
	if got := a.actionLabel(config.ActionProxy, "gone"); !strings.Contains(got, "missing") {
		t.Errorf("dangling proxy = %q, want it flagged", got)
	}
}

func TestRulesUsingCountsEveryReference(t *testing.T) {
	cfg := testConfig()
	a := &App{cfg: cfg}

	if got := a.rulesUsing("p2"); got != 1 {
		t.Errorf("rulesUsing(p2) = %d, want 1", got)
	}
	if got := a.rulesUsing("p1"); got != 0 {
		t.Errorf("rulesUsing(p1) = %d, want 0", got)
	}

	// A profile default that points at a proxy counts too, otherwise removing
	// it would silently break the fallback.
	cfg.Profiles[0].DefaultAction = config.ActionProxy
	cfg.Profiles[0].DefaultProxyID = "p1"
	if got := a.rulesUsing("p1"); got != 1 {
		t.Errorf("rulesUsing(p1) after making it the default = %d, want 1", got)
	}
}

func TestPrimaryProxyPrefersTheDefaultThenTheFirstRule(t *testing.T) {
	cfg := testConfig()
	a := &App{cfg: cfg}

	// Default action is Direct, so the first enabled proxy rule decides.
	if got := a.primaryProxy(); got == nil || got.ID != "p2" {
		t.Errorf("primaryProxy = %v, want p2 from the first proxy rule", got)
	}

	// Once the profile defaults to a proxy, that one wins.
	cfg.Profiles[0].DefaultAction = config.ActionProxy
	cfg.Profiles[0].DefaultProxyID = "p1"
	if got := a.primaryProxy(); got == nil || got.ID != "p1" {
		t.Errorf("primaryProxy = %v, want the profile default p1", got)
	}

	// A profile that names no proxy has none, whatever else is configured.
	// Answering with the first server in the list would have the dashboard
	// test one this profile never uses, and against an unreachable one that
	// means a long wait ending in a failure about an irrelevant proxy.
	cfg.Profiles[0].DefaultAction = config.ActionDirect
	cfg.Profiles[0].Rules = nil
	if got := a.primaryProxy(); got != nil {
		t.Errorf("primaryProxy = %v, want nil for a profile that proxies nothing", got)
	}

	// A proxy rule that is switched off does not count either.
	cfg.Profiles[0].Rules = []config.Rule{
		{Name: "off", Enabled: false, Action: config.ActionProxy, ProxyID: "p1"},
	}
	if got := a.primaryProxy(); got != nil {
		t.Errorf("primaryProxy = %v, want nil when the only proxy rule is disabled", got)
	}

	// And copes with having no proxies configured.
	cfg.Proxies = nil
	if got := a.primaryProxy(); got != nil {
		t.Errorf("primaryProxy = %v, want nil when none are configured", got)
	}
}

// The settings page writes widget state straight back into the configuration
// on every frame, so a round trip has to be lossless or a setting would flip
// itself the moment the page is opened.
func TestSettingsRoundTrip(t *testing.T) {
	cfg := testConfig()
	cfg.Settings = config.Settings{
		ListenPort:      4321,
		ResolveViaProxy: true,
		DNSServer:       "9.9.9.9:53",
		SniffDNS:        false,
		BlockProxiedUDP: true,
		ExcludeLoopback: true,
		EnableIPv6:      false,
		LogConnections:  true,
		AutoStartEngine: false,
		StartMinimized:  true,
		IPProvider:      "ipify",
	}
	want := cfg.Settings

	a := &App{cfg: cfg}
	a.initSettings()

	if changed := a.syncSettings(); changed {
		t.Error("syncSettings reported a change immediately after initSettings")
	}
	if cfg.Settings != want {
		t.Errorf("settings changed on round trip:\n got %+v\nwant %+v", cfg.Settings, want)
	}

	// A genuine widget change must be detected and applied.
	a.set.blockUDP.Value = false
	if changed := a.syncSettings(); !changed {
		t.Error("syncSettings did not report a real change")
	}
	if cfg.Settings.BlockProxiedUDP {
		t.Error("the change was not written back to the configuration")
	}
}

// An unparsable port must leave the stored value alone rather than resetting
// it to zero while the field is being edited.
func TestSettingsIgnoresAnIncompletePort(t *testing.T) {
	cfg := testConfig()
	cfg.Settings.ListenPort = 8080
	a := &App{cfg: cfg}
	a.initSettings()

	a.set.listenPort.SetText("")
	a.syncSettings()
	if cfg.Settings.ListenPort != 8080 {
		t.Errorf("ListenPort = %d, want it left at 8080 while the field is empty", cfg.Settings.ListenPort)
	}

	a.set.listenPort.SetText("70000")
	a.syncSettings()
	if cfg.Settings.ListenPort != 8080 {
		t.Errorf("ListenPort = %d, want an out-of-range value rejected", cfg.Settings.ListenPort)
	}

	a.set.listenPort.SetText("1080")
	a.syncSettings()
	if cfg.Settings.ListenPort != 1080 {
		t.Errorf("ListenPort = %d, want the valid value accepted", cfg.Settings.ListenPort)
	}
}
