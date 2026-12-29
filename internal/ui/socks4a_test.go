package ui

import (
	"testing"

	"goxifier/internal/config"
)

// pickAt is the position of a protocol in the picker.
func pickAt(t *testing.T, want config.ProxyType) int {
	t.Helper()
	for i, k := range pickerTypes {
		if k == want {
			return i
		}
	}
	t.Fatalf("%s is not offered in the picker", want)
	return 0
}

// SOCKS4a is an extension of SOCKS4, so it is chosen by switching the
// extension on rather than by picking a protocol of its own.
func TestTheProtocolPickerDoesNotOffer4aSeparately(t *testing.T) {
	for _, k := range pickerTypes {
		if k == config.ProxySOCKS4A {
			t.Fatal("SOCKS4a is offered as a protocol of its own")
		}
	}
	for _, want := range []config.ProxyType{config.ProxySOCKS5, config.ProxySOCKS4, config.ProxyHTTPS} {
		pickAt(t, want) // fails the test if one is missing
	}
}

// What the form describes has to survive being saved and opened again, in both
// directions: the extension decides which of the two protocols is written, and
// the protocol written decides how the form opens.
func TestTheExtensionRoundTripsThroughTheForm(t *testing.T) {
	a := newTestApp(t)

	cases := []struct {
		name      string
		saved     config.ProxyType
		wantTick  bool
		flip      bool
		wantAfter config.ProxyType
	}{
		{"plain socks4 stays plain", config.ProxySOCKS4, false, false, config.ProxySOCKS4},
		{"socks4 with the box ticked becomes 4a", config.ProxySOCKS4, false, true, config.ProxySOCKS4A},
		{"4a opens with the box ticked", config.ProxySOCKS4A, true, false, config.ProxySOCKS4A},
		{"unticking 4a goes back to socks4", config.ProxySOCKS4A, true, true, config.ProxySOCKS4},
	}
	for _, c := range cases {
		m := newProxyModal(a, config.Proxy{
			ID: "p1", Type: c.saved, Host: "127.0.0.1", Port: 1080,
		}, 0)

		if pickerTypes[m.kind.index] != config.ProxySOCKS4 {
			t.Errorf("%s: the picker opened on %s, want SOCKS4",
				c.name, pickerTypes[m.kind.index])
		}
		if m.socks4a.Value != c.wantTick {
			t.Errorf("%s: the extension opened %v, want %v", c.name, m.socks4a.Value, c.wantTick)
		}
		if c.flip {
			m.socks4a.Value = !m.socks4a.Value
		}
		got, problem := m.collect()
		if problem != "" {
			t.Fatalf("%s: collect: %s", c.name, problem)
		}
		if got.Type != c.wantAfter {
			t.Errorf("%s: saved as %s, want %s", c.name, got.Type, c.wantAfter)
		}
	}
}

// SOCKS4 has no password, so the editor shows no box for one and nothing that
// was typed for another protocol survives being saved as SOCKS4.
func TestSOCKS4HasNoPassword(t *testing.T) {
	a := newTestApp(t)
	m := newProxyModal(a, config.Proxy{
		ID: "p1", Type: config.ProxySOCKS5, Host: "127.0.0.1", Port: 1080,
		Username: "swissky", Password: "hunter2",
	}, 0)

	if !m.selectedType().UsesPassword() {
		t.Fatal("SOCKS5 was said to have no password")
	}
	if m.credentialNote() != "" {
		t.Error("SOCKS5 carries a note about a missing password box")
	}

	m.kind.set(pickAt(t, config.ProxySOCKS4))
	if m.selectedType().UsesPassword() {
		t.Error("SOCKS4 was said to have a password")
	}
	if m.credentialNote() == "" {
		t.Error("nothing explains the absent password box")
	}

	got, problem := m.collect()
	if problem != "" {
		t.Fatalf("collect: %s", problem)
	}
	if got.Password != "" {
		t.Errorf("a SOCKS4 proxy was saved with the password %q", got.Password)
	}
	if got.Username != "swissky" {
		t.Errorf("the user id was lost: %q", got.Username)
	}

	// Switching back within the same dialog keeps what was typed, so passing
	// through SOCKS4 on the way to something else is not destructive.
	m.kind.set(pickAt(t, config.ProxySOCKS5))
	got, problem = m.collect()
	if problem != "" {
		t.Fatalf("collect: %s", problem)
	}
	if got.Password != "hunter2" {
		t.Errorf("the password did not come back: %q", got.Password)
	}
}

// The extension means nothing to the other protocols, so a proxy that is not
// SOCKS4 must not be saved as 4a whatever the box was left at.
func TestTheExtensionOnlyAppliesToSOCKS4(t *testing.T) {
	a := newTestApp(t)
	m := newProxyModal(a, config.Proxy{
		ID: "p1", Type: config.ProxySOCKS4A, Host: "127.0.0.1", Port: 1080,
	}, 0)
	if !m.socks4a.Value {
		t.Fatal("the extension did not open switched on")
	}

	for _, kind := range []config.ProxyType{config.ProxySOCKS5, config.ProxyHTTPS} {
		m.kind.set(pickAt(t, kind))
		got, problem := m.collect()
		if problem != "" {
			t.Fatalf("collect: %s", problem)
		}
		if got.Type != kind {
			t.Errorf("with the extension still ticked, %s was saved as %s", kind, got.Type)
		}
	}
}
