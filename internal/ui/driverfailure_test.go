package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"goxifier/internal/divert"
	"goxifier/internal/setup"
)

// A missing driver has one answer and it is a button on the settings page, so
// the failure takes the user there rather than to a dialog that only names the
// problem.
func TestADriverFailureOpensTheSettingsPage(t *testing.T) {
	a := newTestApp(t)
	a.current = pageDashboard

	err := fmt.Errorf("%w: WinDivert.dll was not found next to the executable", divert.ErrDriverUnavailable)
	a.reportStartFailure(err)

	if a.current != pageSettings {
		t.Errorf("the page is %v, want the settings page", a.current)
	}
	if a.modal != nil {
		t.Error("a dialog was opened as well as the redirect")
	}
	if a.driverErr == "" {
		t.Error("the reason for the redirect was not kept to show on arrival")
	}
	// Scrolled to the driver box, which is the last section: arriving at the
	// top of the page would hide the point of the visit.
	if got := a.lists[pageSettings].Position.First; got != driverSection {
		t.Errorf("the settings list starts at %d, want the driver section at %d", got, driverSection)
	}
}

// The wrapping has to survive whatever the engine adds on the way up, or the
// redirect would only work for one exact error.
func TestADriverFailureIsRecognisedThroughWrapping(t *testing.T) {
	wrapped := fmt.Errorf("start: %w", fmt.Errorf("%w: load C:\\x\\WinDivert.dll: bad image",
		divert.ErrDriverUnavailable))
	if !errors.Is(wrapped, divert.ErrDriverUnavailable) {
		t.Fatal("a wrapped driver error is not recognised")
	}

	a := newTestApp(t)
	a.reportStartFailure(wrapped)
	if a.current != pageSettings || a.driverErr == "" {
		t.Errorf("a wrapped driver failure did not redirect: page=%v err=%q", a.current, a.driverErr)
	}
}

// Anything else still gets a dialog: there is nowhere more useful to send
// someone whose proxy port is already taken.
func TestOtherStartFailuresStillOpenADialog(t *testing.T) {
	a := newTestApp(t)
	a.current = pageDashboard
	a.reportStartFailure(errors.New("listen tcp :1080: address already in use"))

	if a.modal == nil {
		t.Error("no dialog was opened for a failure with no page to send the user to")
	}
	if a.current != pageDashboard {
		t.Errorf("the page changed to %v for a failure that is not about the driver", a.current)
	}
	if a.driverErr != "" {
		t.Errorf("an unrelated failure was recorded as a driver problem: %q", a.driverErr)
	}
}

// The button is the one thing to do when the driver is not usable, and is
// coloured like the stopped engine to say so.
func TestInstallButtonIsAmberOnlyWhenItIsNeeded(t *testing.T) {
	cases := []struct {
		name      string
		check     setup.Check
		driverErr string
		want      buttonKind
	}{
		{"verified", setup.Check{Verdict: setup.Verified}, "", btnGhost},
		{"missing", setup.Check{Verdict: setup.NotInstalled}, "", btnAmber},
		{"not the pinned build", setup.Check{Verdict: setup.Mismatch}, "", btnAmber},
		{"could not be checked", setup.Check{Verdict: setup.Unreadable}, "", btnAmber},
		{"verified but the load failed", setup.Check{Verdict: setup.Verified}, "load failed", btnAmber},
	}
	for _, c := range cases {
		if got := driverButtonKind(c.check, c.driverErr); got != c.want {
			t.Errorf("%s: button kind = %v, want %v", c.name, got, c.want)
		}
	}
}

// The badge is the cue that the driver on disk is the one the pinned release
// published, so each verdict has to say something different.
func TestTheDriverBadgeSaysWhichVerdictItIs(t *testing.T) {
	seen := map[string]bool{}
	for _, v := range []setup.Verdict{setup.Verified, setup.Mismatch, setup.Unreadable, setup.NotInstalled} {
		state, _, badge, _ := driverState(setup.Check{Verdict: v, Offending: []string{"WinDivert.dll"}})
		if state == "" {
			t.Errorf("verdict %v has no state line", v)
		}
		if v != setup.NotInstalled && badge == "" {
			t.Errorf("verdict %v shows no badge", v)
		}
		if seen[state+"|"+badge] {
			t.Errorf("verdict %v reads the same as another one: %q %q", v, state, badge)
		}
		seen[state+"|"+badge] = true

		if detail := driverDetail(setup.Check{Verdict: v, Offending: []string{"WinDivert.dll"}}); detail == "" {
			t.Errorf("verdict %v has no explanation under it", v)
		}
	}

	// Only a verified driver may say so.
	if _, _, badge, _ := driverState(setup.Check{Verdict: setup.Mismatch}); strings.Contains(badge, "verified") {
		t.Errorf("a mismatched driver is badged %q", badge)
	}
}

// The settings page has to draw with a complaint on it, since that is the
// state the user is sent into.
func TestTheDriverSectionDrawsWithAComplaint(t *testing.T) {
	a := newTestApp(t)
	a.initSettings()
	a.driverErr = "WinDivert.dll was not found next to the executable"
	gtx := exactGtx(900, 500)
	if dims := a.maintenanceSection("")(gtx); dims.Size.Y == 0 {
		t.Error("the driver section drew nothing")
	}
}
