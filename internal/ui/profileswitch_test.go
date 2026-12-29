package ui

import "testing"

// Applying a profile to a running engine only changes what the rules say about
// the next connection. The redirector, the resolver and the filters were built
// at the last start, and the connections already open were let through under
// the old profile. So a profile change while the engine runs has to restart it,
// and must not when there is nothing to restart or when a start or stop is
// already in flight.
func TestWhatAProfileChangeDoesAboutTheEngine(t *testing.T) {
	cases := []struct {
		name    string
		running bool
		busy    bool
		want    profileSwitchAction
	}{
		{"stopped", false, false, switchCheckOnly},
		{"carrying traffic", true, false, switchRestart},
		{"still starting", false, true, switchLeaveAlone},
		{"still stopping", true, true, switchLeaveAlone},
	}
	for _, c := range cases {
		if got := profileSwitch(c.running, c.busy); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// Adding a profile makes it the active one, which is a change of profile like
// any other. Renaming the active one is not: the routing is the same, and
// restarting would drop every tunnelled connection over a change of label.
func TestAddingAProfileIsASwitchButRenamingIsNot(t *testing.T) {
	a := newTestApp(t)
	checks := recordChecks(a)

	m := newProfileModal(a)
	m.mode = profileNaming
	m.target = -1
	m.nameEd.SetText("Fresh")
	gtx := exactGtx(700, 500)
	m.accept.Click()
	m.layoutNaming(gtx, a)

	if a.cfg.ActiveProfile != "Fresh" {
		t.Fatalf("ActiveProfile = %q, want the profile just added", a.cfg.ActiveProfile)
	}
	if len(*checks) != 1 {
		t.Fatalf("adding a profile made %d address checks, want 1", len(*checks))
	}

	// Renaming the active profile: the name on screen changes, the routing
	// does not.
	before := len(*checks)
	m.mode = profileNaming
	m.target = len(a.cfg.Profiles) - 1
	m.nameEd.SetText("Renamed")
	m.accept.Click()
	m.layoutNaming(gtx, a)

	if a.cfg.ActiveProfile != "Renamed" {
		t.Errorf("ActiveProfile = %q, want the rename to follow", a.cfg.ActiveProfile)
	}
	if len(*checks) != before+1 {
		t.Errorf("a rename made %d checks, want the one that keeps the dashboard current",
			len(*checks)-before)
	}
}

// The exit shown on the dashboard belonged to the profile that has stopped
// being enforced. Left behind, the flag and the map marker would go on naming
// a country the traffic no longer leaves from.
func TestStoppingForgetsTheExitAddress(t *testing.T) {
	a := newTestApp(t)
	a.proxyIP, a.proxyCC = "198.51.100.7", "SG"
	a.stopEngine()

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.proxyIP != "" || a.proxyCC != "" {
		t.Errorf("the old exit is still shown: %q in %q", a.proxyIP, a.proxyCC)
	}
}
