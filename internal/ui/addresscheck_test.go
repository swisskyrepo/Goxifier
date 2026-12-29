package ui

import (
	"errors"
	"testing"
)

// A profile that proxies nothing has nothing to compare against. The exit
// column shows the machine's own address, because that is where its traffic
// really leaves from, and the line underneath says so.
func TestStatusForAProfileWithNoProxy(t *testing.T) {
	direct := lookup{ip: "203.0.113.42", done: true}
	got := addressStatus(direct, lookup{}, true)
	want := "The active profile uses no proxy, so both addresses are your own"
	if got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
}

// The exit address is only in doubt until the answer arrives. With no proxy to
// ask, the direct answer settles both sides at once.
func TestNoProxyStopsCheckingAsSoonAsTheDirectAnswerLands(t *testing.T) {
	if got := addressStatus(lookup{}, lookup{}, true); got != statusChecking {
		t.Errorf("before any answer the status is %q, want %q", got, statusChecking)
	}
	direct := lookup{ip: "203.0.113.42", done: true}
	if got := addressStatus(direct, lookup{}, true); got == statusChecking {
		t.Error("the check was still waiting after the only answer it needed had arrived")
	}
}

// With a proxy configured, one answer is not enough: the comparison is the
// point, so the line keeps saying so until both are in.
func TestCheckingUntilBothAnswersAreIn(t *testing.T) {
	direct := lookup{ip: "203.0.113.42", done: true}
	via := lookup{ip: "198.51.100.7", done: true}

	if got := addressStatus(direct, lookup{}, false); got != statusChecking {
		t.Errorf("with the proxy still outstanding the status is %q, want %q", got, statusChecking)
	}
	if got := addressStatus(lookup{}, via, false); got != statusChecking {
		t.Errorf("with the direct side still outstanding the status is %q, want %q", got, statusChecking)
	}
	if got := addressStatus(direct, via, false); got != "" {
		t.Errorf("two different addresses reported %q, want no complaint", got)
	}
}

// The failures a real proxy can have still have to be reported.
func TestStatusForTheOtherOutcomes(t *testing.T) {
	direct := lookup{ip: "203.0.113.42", done: true}
	failed := lookup{err: errors.New("context deadline exceeded"), done: true}

	if got := addressStatus(direct, failed, false); got == "" || got == statusChecking {
		t.Errorf("a failed proxy check reported %q, want a complaint", got)
	}
	if got := addressStatus(failed, failed, false); got != "No address service could be reached" {
		t.Errorf("both sides failing reported %q", got)
	}
	same := lookup{ip: "203.0.113.42", done: true}
	if got := addressStatus(direct, same, false); got == "" {
		t.Error("a proxy that does not change the exit point said nothing about it")
	}
}

// The mirrored address must not be shown in the green that means a tunnel is
// carrying traffic, and must not be left empty either.
func TestNoProxyPublishesTheDirectAddressOnBothSides(t *testing.T) {
	a := newTestApp(t)
	a.mu.Lock()
	a.ipGen = 1
	a.mu.Unlock()

	direct := lookup{ip: "203.0.113.42", done: true}
	if !a.publishAddresses(1, direct, lookup{}, true) {
		t.Fatal("the publish was rejected as stale")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.directIP != "203.0.113.42" {
		t.Errorf("direct address = %q", a.directIP)
	}
	if a.proxyIP != a.directIP {
		t.Errorf("exit address = %q, want the direct one %q", a.proxyIP, a.directIP)
	}
}

// An answer from a check that has been superseded must not land on the
// dashboard, however late it arrives.
func TestAStaleAnswerIsDropped(t *testing.T) {
	a := newTestApp(t)
	a.mu.Lock()
	a.ipGen = 7
	a.mu.Unlock()

	if a.publishAddresses(6, lookup{ip: "203.0.113.9", done: true}, lookup{}, false) {
		t.Error("an answer from an older check was accepted")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.directIP != "" {
		t.Errorf("the stale answer was published anyway: %q", a.directIP)
	}
}
