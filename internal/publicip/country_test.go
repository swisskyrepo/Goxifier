package publicip

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseCountry(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		field string
		want  string
		fail  bool
	}{
		{name: "bare code", body: "FR\n", want: "FR"},
		{name: "lower case", body: "fr", want: "FR"},
		{name: "json", body: `{"ip":"8.8.8.8","country":"US"}`, field: "country", want: "US"},
		{name: "json missing field", body: `{"ip":"8.8.8.8"}`, field: "country", fail: true},
		{name: "html page", body: "<!doctype html><html>", fail: true},
		{name: "three letters", body: "FRA", fail: true},
		{name: "empty", body: "", fail: true},
		{name: "digits", body: "12", fail: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseCountry([]byte(c.body), c.field)
			if c.fail {
				if err == nil {
					t.Fatalf("parseCountry(%q) = %q, want an error", c.body, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCountry(%q): %v", c.body, err)
			}
			if got != c.want {
				t.Errorf("parseCountry(%q) = %q, want %q", c.body, got, c.want)
			}
		})
	}
}

// A service that is down must not stop the next one from being asked.
func TestLookupCountryFallsBackToTheNextService(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer dead.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("SE\n"))
	}))
	defer good.Close()

	restore := CountryServices
	CountryServices = []CountryService{
		{Name: "dead", URL: dead.URL + "/%s"},
		{Name: "good", URL: good.URL + "/%s"},
	}
	defer func() { CountryServices = restore }()

	got, err := LookupCountry(context.Background(), http.DefaultTransport, "8.8.8.8")
	if err != nil {
		t.Fatalf("LookupCountry: %v", err)
	}
	if got != "SE" {
		t.Errorf("LookupCountry = %q, want %q", got, "SE")
	}
}

// The address is part of the request, so a value that is not one would be
// pasted into a URL. It is rejected before any request is made.
func TestLookupCountryRejectsSomethingThatIsNotAnAddress(t *testing.T) {
	if _, err := LookupCountry(context.Background(), http.DefaultTransport, "example.com/../x"); err == nil {
		t.Error("a non-address was accepted")
	}
}
