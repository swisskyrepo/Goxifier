package publicip

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParsePlainText(t *testing.T) {
	// Several of these services end the address with a newline.
	got, err := parse([]byte("203.0.113.7\n"), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got != "203.0.113.7" {
		t.Errorf("parse = %q, want 203.0.113.7", got)
	}
}

func TestParseIPv6(t *testing.T) {
	got, err := parse([]byte("  2001:db8::1  "), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got != "2001:db8::1" {
		t.Errorf("parse = %q, want 2001:db8::1", got)
	}
}

func TestParseJSON(t *testing.T) {
	got, err := parse([]byte(`{"origin": "203.0.113.7"}`), true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got != "203.0.113.7" {
		t.Errorf("parse = %q, want 203.0.113.7", got)
	}
}

// Behind a proxy, httpbin can answer with the whole forwarded chain. The first
// element is the address the service saw the connection come from, which is
// what the dashboard is comparing.
func TestParseJSONForwardedChain(t *testing.T) {
	got, err := parse([]byte(`{"origin": "203.0.113.7, 198.51.100.4"}`), true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got != "203.0.113.7" {
		t.Errorf("parse = %q, want the first address 203.0.113.7", got)
	}
}

// A service that answers with an error page or a captive portal must not be
// reported as an address.
func TestParseRejectsNonAddress(t *testing.T) {
	if _, err := parse([]byte("<html>Service unavailable</html>"), false); err == nil {
		t.Error("parse accepted an HTML page as an address")
	}
	if _, err := parse([]byte("not json"), true); err == nil {
		t.Error("parse accepted malformed JSON")
	}
}

func TestFindUnknownFallsBackToDefault(t *testing.T) {
	for _, id := range []string{"", "nonesuch", "ipinfo.io"} {
		if got := Find(id).ID; got != DefaultID {
			t.Errorf("Find(%q) = %q, want the default %q", id, got, DefaultID)
		}
	}
	if got := Find("IPIFY").ID; got != "ipify" {
		t.Errorf("Find is case sensitive: got %q, want ipify", got)
	}
}

func TestDefaultIsAmazonAndIsInTheCatalogue(t *testing.T) {
	if DefaultID != "amazonaws" {
		t.Errorf("DefaultID = %q, want amazonaws", DefaultID)
	}
	if !IsKnown(DefaultID) {
		t.Fatal("the default provider is not in the catalogue")
	}
	if IsKnown("nonesuch") {
		t.Error("IsKnown accepted a name that is not in the catalogue")
	}
}

func TestOrderPutsThePreferredFirstAndKeepsTheRest(t *testing.T) {
	order := Order("httpbin")
	if len(order) != len(Providers) {
		t.Fatalf("Order returned %d providers, want all %d", len(order), len(Providers))
	}
	if order[0].ID != "httpbin" {
		t.Errorf("Order[0] = %q, want the preferred httpbin", order[0].ID)
	}
	seen := map[string]bool{}
	for _, p := range order {
		if seen[p.ID] {
			t.Errorf("Order repeated %q", p.ID)
		}
		seen[p.ID] = true
	}
	for _, p := range Providers {
		if !seen[p.ID] {
			t.Errorf("Order dropped %q", p.ID)
		}
	}
}

func TestOrderWithUnknownStartsAtTheDefault(t *testing.T) {
	if got := Order("nonesuch")[0].ID; got != DefaultID {
		t.Errorf("Order(unknown)[0] = %q, want the default %q", got, DefaultID)
	}
}

// The point of the catalogue: one dead service must not stop the check.
func TestLookupFallsBackPastFailures(t *testing.T) {
	var asked []string
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, "broken")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer broken.Close()
	junk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, "junk")
		_, _ = w.Write([]byte("<html>sign in to continue</html>"))
	}))
	defer junk.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, "good")
		_, _ = w.Write([]byte("203.0.113.7\n"))
	}))
	defer good.Close()

	order := []Provider{
		{ID: "broken", Name: "broken", URL: broken.URL},
		{ID: "junk", Name: "junk", URL: junk.URL},
		{ID: "good", Name: "good", URL: good.URL},
	}
	ip, used, err := lookupIn(context.Background(), http.DefaultTransport, order)
	if err != nil {
		t.Fatalf("lookupIn: %v", err)
	}
	if ip != "203.0.113.7" {
		t.Errorf("ip = %q, want 203.0.113.7", ip)
	}
	if used.ID != "good" {
		t.Errorf("used = %q, want good", used.ID)
	}
	if strings.Join(asked, ",") != "broken,junk,good" {
		t.Errorf("asked %v, want each service in order until one answered", asked)
	}
}

// Once one answers, the rest must be left alone.
func TestLookupStopsAtTheFirstAnswer(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("203.0.113.7"))
	}))
	defer srv.Close()

	order := []Provider{
		{ID: "a", Name: "a", URL: srv.URL},
		{ID: "b", Name: "b", URL: srv.URL},
	}
	if _, used, err := lookupIn(context.Background(), http.DefaultTransport, order); err != nil || used.ID != "a" {
		t.Fatalf("lookupIn = %q, %v; want a, nil", used.ID, err)
	}
	if hits != 1 {
		t.Errorf("asked %d services, want 1", hits)
	}
}

// When every service fails the caller gets the first failure, which is the one
// about the service the user chose.
func TestLookupReportsTheFirstFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	order := []Provider{
		{ID: "first", Name: "first-service", URL: srv.URL},
		{ID: "second", Name: "second-service", URL: srv.URL},
	}
	_, _, err := lookupIn(context.Background(), http.DefaultTransport, order)
	if err == nil {
		t.Fatal("lookupIn succeeded with every service failing")
	}
	if !strings.Contains(err.Error(), "first-service") {
		t.Errorf("error = %v, want it to name first-service", err)
	}
}

// A cancelled check must not keep working through the rest of the list.
func TestLookupStopsWhenTheContextIsDone(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	order := []Provider{
		{ID: "a", Name: "a", URL: srv.URL},
		{ID: "b", Name: "b", URL: srv.URL},
		{ID: "c", Name: "c", URL: srv.URL},
	}
	if _, _, err := lookupIn(ctx, http.DefaultTransport, order); err == nil {
		t.Fatal("lookupIn succeeded on a cancelled context")
	}
	if hits > 1 {
		t.Errorf("kept asking after cancellation: %d requests", hits)
	}
}

// Some of these services answer a browser with an HTML page and only give the
// bare address to a plain client.
func TestLookupSendsACurlUserAgent(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte("203.0.113.7"))
	}))
	defer srv.Close()

	if _, err := Lookup(context.Background(), http.DefaultTransport, Provider{ID: "t", Name: "t", URL: srv.URL}); err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if !strings.HasPrefix(ua, "curl/") {
		t.Errorf("User-Agent = %q, want a curl user agent", ua)
	}
}

// A service that streams endlessly must not be read into memory forever.
func TestLookupCapsTheBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxBody*4)))
	}))
	defer srv.Close()

	if _, err := Lookup(context.Background(), http.DefaultTransport, Provider{ID: "t", Name: "t", URL: srv.URL}); err == nil {
		t.Error("Lookup accepted a flood of junk as an address")
	}
}

// Every entry has to be usable by the settings page and by the configuration.
func TestCatalogueIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Providers {
		if p.ID == "" || p.Name == "" || p.Short == "" {
			t.Errorf("provider %+v has an empty label", p)
		}
		if !strings.HasPrefix(p.URL, "https://") {
			t.Errorf("provider %q uses %q; the address check must not go out in the clear", p.ID, p.URL)
		}
		if seen[p.ID] {
			t.Errorf("duplicate provider ID %q", p.ID)
		}
		seen[p.ID] = true
	}
}
