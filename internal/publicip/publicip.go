// Package publicip reports the address the machine appears to come from, by
// asking one of several public services.
//
// Any single service can be down, rate limiting, or blocked by the proxy in
// use, so a lookup falls back through the rest of the list before giving up.
package publicip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// Provider is one address service.
type Provider struct {
	ID string
	// Name is the service as a user would recognise it; Short fits a button.
	Name  string
	Short string
	URL   string
	// JSON marks a service that answers with {"origin": "1.2.3.4"} instead of
	// the bare address.
	JSON bool
}

// DefaultID is the service used unless the configuration names another.
const DefaultID = "amazonaws"

// Providers is the catalogue, in fallback order.
var Providers = []Provider{
	{ID: "amazonaws", Short: "AWS", Name: "checkip.amazonaws.com", URL: "https://checkip.amazonaws.com"},
	{ID: "icanhazip", Short: "icanhazip", Name: "icanhazip.com", URL: "https://icanhazip.com"},
	{ID: "ipify", Short: "ipify", Name: "api.ipify.org", URL: "https://api.ipify.org"},
	{ID: "ipinfo", Short: "ipinfo", Name: "ipinfo.io/ip", URL: "https://ipinfo.io/ip"},
	{ID: "httpbin", Short: "httpbin", Name: "httpbin.org/ip", URL: "https://httpbin.org/ip", JSON: true},
	{ID: "ipecho", Short: "ipecho", Name: "ipecho.net/plain", URL: "https://ipecho.net/plain"},
}

// attemptTimeout bounds one service. It is deliberately short: the point of
// having six is to move on quickly rather than wait out a dead one.
const attemptTimeout = 6 * time.Second

// maxBody caps what is read from a service that answers with something
// unexpected.
const maxBody = 512

// Find returns the named provider, or the default when the name is unknown or
// empty.
func Find(id string) Provider {
	for _, p := range Providers {
		if strings.EqualFold(p.ID, id) {
			return p
		}
	}
	for _, p := range Providers {
		if p.ID == DefaultID {
			return p
		}
	}
	return Providers[0]
}

// IsKnown reports whether id names a provider.
func IsKnown(id string) bool {
	for _, p := range Providers {
		if strings.EqualFold(p.ID, id) {
			return true
		}
	}
	return false
}

// Order puts the preferred provider first and keeps the rest in catalogue
// order behind it.
func Order(preferredID string) []Provider {
	first := Find(preferredID)
	out := make([]Provider, 0, len(Providers))
	out = append(out, first)
	for _, p := range Providers {
		if p.ID != first.ID {
			out = append(out, p)
		}
	}
	return out
}

// Lookup asks one service for the address.
func Lookup(ctx context.Context, tr http.RoundTripper, p Provider) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.URL, nil)
	if err != nil {
		return "", fmt.Errorf("%s: %w", p.Name, err)
	}
	// Some of these services return an HTML page to a browser user agent and
	// the bare address to everything else.
	req.Header.Set("User-Agent", "curl/8")

	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w", p.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: returned %s", p.Name, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", fmt.Errorf("%s: %w", p.Name, err)
	}
	ip, err := parse(body, p.JSON)
	if err != nil {
		return "", fmt.Errorf("%s: %w", p.Name, err)
	}
	return ip, nil
}

// LookupWithFallback tries the preferred service and then the others, and
// reports which one answered.
func LookupWithFallback(ctx context.Context, tr http.RoundTripper, preferredID string) (string, Provider, error) {
	return lookupIn(ctx, tr, Order(preferredID))
}

func lookupIn(ctx context.Context, tr http.RoundTripper, order []Provider) (string, Provider, error) {
	var firstErr error
	for _, p := range order {
		ip, err := Lookup(ctx, tr, p)
		if err == nil {
			return ip, p, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		// The caller's deadline has passed; trying the rest would only make
		// the interface wait longer for the same answer.
		if ctx.Err() != nil {
			break
		}
	}
	if firstErr == nil {
		firstErr = errors.New("no address service was tried")
	}
	return "", Provider{}, firstErr
}

// parse extracts the address from a service's reply.
func parse(body []byte, isJSON bool) (string, error) {
	raw := strings.TrimSpace(string(body))
	if isJSON {
		var doc struct {
			Origin string `json:"origin"`
		}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return "", fmt.Errorf("unexpected reply: %w", err)
		}
		// Behind a proxy this service can answer with the whole forwarded
		// chain, closest client first.
		raw = strings.TrimSpace(strings.Split(doc.Origin, ",")[0])
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return "", fmt.Errorf("unexpected reply %q", truncate(raw, 40))
	}
	return addr.String(), nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
