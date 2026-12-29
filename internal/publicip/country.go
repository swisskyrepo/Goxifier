package publicip

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
)

// CountryService is a service that names the country an address belongs to.
// The address is passed in rather than inferred, so the answer does not depend
// on which way the request travelled.
type CountryService struct {
	Name string
	// URL carries a single %s, replaced by the address.
	URL string
	// JSONField names the member holding the country code, empty when the
	// service answers with the bare code.
	JSONField string
}

// CountryServices is the fallback order. Both are free and need no key.
var CountryServices = []CountryService{
	{Name: "api.country.is", URL: "https://api.country.is/%s", JSONField: "country"},
	{Name: "ipinfo.io", URL: "https://ipinfo.io/%s/country"},
}

// LookupCountry reports the ISO 3166-1 alpha-2 code of the country ip is
// registered in, upper cased. It is decoration for the dashboard rather than
// something a decision rests on, so the caller is expected to treat a failure
// as "no flag" rather than as an error worth reporting.
func LookupCountry(ctx context.Context, tr http.RoundTripper, ip string) (string, error) {
	if _, err := netip.ParseAddr(ip); err != nil {
		return "", fmt.Errorf("not an address: %q", ip)
	}
	var firstErr error
	for _, s := range CountryServices {
		code, err := lookupCountryFrom(ctx, tr, s, ip)
		if err == nil {
			return code, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return "", firstErr
}

func lookupCountryFrom(ctx context.Context, tr http.RoundTripper, s CountryService, ip string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(s.URL, ip), nil)
	if err != nil {
		return "", fmt.Errorf("%s: %w", s.Name, err)
	}
	req.Header.Set("User-Agent", "curl/8")

	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w", s.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: returned %s", s.Name, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", fmt.Errorf("%s: %w", s.Name, err)
	}
	code, err := parseCountry(body, s.JSONField)
	if err != nil {
		return "", fmt.Errorf("%s: %w", s.Name, err)
	}
	return code, nil
}

// parseCountry pulls the code out of a reply and checks it is one.
func parseCountry(body []byte, field string) (string, error) {
	raw := strings.TrimSpace(string(body))
	if field != "" {
		var doc map[string]any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return "", fmt.Errorf("unexpected reply: %w", err)
		}
		s, _ := doc[field].(string)
		raw = strings.TrimSpace(s)
	}
	code := strings.ToUpper(raw)
	if !isCountryCode(code) {
		return "", fmt.Errorf("unexpected reply %q", truncate(raw, 40))
	}
	return code, nil
}

// isCountryCode reports whether s is two ASCII letters, which is all an
// alpha-2 code ever is.
func isCountryCode(s string) bool {
	if len(s) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}
