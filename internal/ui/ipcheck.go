package ui

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"goxifier/internal/config"
	"goxifier/internal/publicip"
	"goxifier/internal/upstream"
)

// addressCheck is everything a check needs. It is gathered by the caller on
// the interface goroutine, because it all comes out of the configuration the
// frame is drawing from.
type addressCheck struct {
	proxy    *config.Proxy
	provider string
}

// addressCheckParams collects the current settings. Call it from the interface
// goroutine.
func (a *App) addressCheckParams() addressCheck {
	return addressCheck{
		proxy:    a.primaryProxy(),
		provider: a.cfg.Settings.IPProvider,
	}
}

// refreshIPs looks up the public address twice: once straight out of the
// machine and once through the proxy the active profile would use. The pair is
// what tells the user at a glance whether the tunnel is really carrying
// traffic. Both requests come from this process, which the engine never
// intercepts, so the direct result stays honest while proxifying is on.
func (a *App) refreshIPs(c addressCheck) {
	a.mu.Lock()
	// Switching profiles starts a check, so several can be in flight at once.
	// Only the newest is allowed to publish its result, or a slow one against
	// an unreachable proxy would overwrite a fresher answer minutes later.
	a.ipGen++
	gen := a.ipGen
	a.ipStatus = statusChecking
	a.directIP = ""
	a.proxyIP = ""
	a.directCC = ""
	a.proxyCC = ""
	a.noProxy = c.proxy == nil
	a.mu.Unlock()
	a.invalidate()

	// Long enough for the fallback chain to work through several unresponsive
	// services; each attempt is bounded separately.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	directCh := make(chan lookup, 1)
	go func() {
		ip, used, err := publicip.LookupWithFallback(ctx, directTransport(), c.provider)
		directCh <- lookup{ip, used, err, true}
	}()

	// With no proxy in the profile there is nothing to ask on the other side,
	// and a nil channel never fires, so the loop below waits for one answer
	// instead of two.
	var proxyCh chan lookup
	if c.proxy != nil {
		proxyCh = make(chan lookup, 1)
		go func() {
			ip, used, err := publicip.LookupWithFallback(ctx, proxyTransport(c.proxy), c.provider)
			proxyCh <- lookup{ip, used, err, true}
		}()
	}

	// Each answer is published as it arrives rather than both at the end. The
	// two are independent, and a direct address that is already known has no
	// business waiting on a proxy that may be taking half a minute to fail.
	var direct, via lookup
	waiting := 1
	if proxyCh != nil {
		waiting = 2
	}
	for i := 0; i < waiting; i++ {
		select {
		case direct = <-directCh:
			a.reportFallback(c, "direct", direct)
		case via = <-proxyCh:
			a.reportFallback(c, "proxied", via)
		}
		if !a.publishAddresses(gen, direct, via, c.proxy == nil) {
			return // a newer check has taken over
		}
	}

	// The flags come second, on their own, so that waiting on a geolocation
	// service never holds up the addresses themselves.
	a.refreshFlags(ctx, c, gen, direct.ip, via.ip)
}

// statusChecking is shown while an answer is still outstanding.
const statusChecking = "Checking..."

// lookup is one side's answer. done separates "not back yet" from "came back
// with nothing", which read the same in the fields alone.
type lookup struct {
	ip   string
	used publicip.Provider
	err  error
	done bool
}

// publishAddresses puts what is known so far on the dashboard, and reports
// whether this check is still the current one.
func (a *App) publishAddresses(gen uint64, direct, via lookup, noProxy bool) bool {
	a.mu.Lock()
	if gen != a.ipGen {
		a.mu.Unlock()
		return false
	}
	a.directIP = direct.ip
	a.proxyIP = via.ip
	// Set here rather than only at the start of the check, so that what the
	// dashboard is told about the pair and how it is asked to colour it can
	// never disagree.
	a.noProxy = noProxy
	if noProxy {
		// Nothing is tunnelled, so the address traffic leaves from is the one
		// the machine already has. Showing it on both sides says that plainly;
		// leaving the column empty would look like a check that had failed.
		a.proxyIP = direct.ip
	}
	a.ipStatus = addressStatus(direct, via, noProxy)
	a.mu.Unlock()
	a.invalidate()
	return true
}

// addressStatus is the line under the two addresses.
func addressStatus(direct, via lookup, noProxy bool) string {
	if !direct.done || (!noProxy && !via.done) {
		return statusChecking
	}
	switch {
	case noProxy:
		return "The active profile uses no proxy, so both addresses are your own"
	case direct.err != nil && via.err != nil:
		return "No address service could be reached"
	case via.err != nil:
		return "Proxy check failed: " + shortErr(via.err)
	case direct.err != nil:
		return ""
	case direct.ip == via.ip:
		return "Both addresses match, so the proxy is not changing your exit point"
	default:
		return ""
	}
}

// reportFallback notes in the log that a service other than the chosen one
// answered. A fallback is the feature working, not a problem to act on, so it
// does not belong on the status line.
func (a *App) reportFallback(c addressCheck, what string, r lookup) {
	preferred := publicip.Find(c.provider)
	if r.done && r.err == nil && r.used.ID != preferred.ID {
		a.lg.Infof("%s address check fell back to %s because %s did not answer",
			what, r.used.Name, preferred.Name)
	}
}

// refreshFlags fills in the country of each address it was given. Which
// country an address belongs to is a fact about the address rather than about
// the route, but each lookup still travels the way its address was found, so
// that asking about the proxy's address does not put a request on the direct
// path. This is decoration: a failure leaves the flag off and says nothing,
// because a missing flag is self-explanatory and a warning about one would
// only draw the eye away from the addresses.
func (a *App) refreshFlags(ctx context.Context, c addressCheck, gen uint64, directIP, proxyIP string) {
	set := func(dst *string, code string) {
		if code == "" {
			return
		}
		a.mu.Lock()
		if gen == a.ipGen {
			*dst = code
		}
		a.mu.Unlock()
		a.invalidate()
	}

	var wg sync.WaitGroup
	if directIP != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := publicip.LookupCountry(ctx, directTransport(), directIP)
			set(&a.directCC, code)
			if c.proxy == nil {
				// The same address is shown on both sides, so it carries the
				// same flag, and there is no second lookup to make.
				set(&a.proxyCC, code)
			}
		}()
	}
	if proxyIP != "" && c.proxy != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := publicip.LookupCountry(ctx, proxyTransport(c.proxy), proxyIP)
			set(&a.proxyCC, code)
		}()
	}
	wg.Wait()
}

func (a *App) invalidate() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

// primaryProxy is the proxy the active profile relies on: its default when
// that default is Proxy, otherwise the one named by the first enabled proxy
// rule. It returns a copy so that a check running in the background cannot
// read the proxy list while the interface is editing it.
//
// A profile that sends everything direct answers nil, and that is the point.
// Falling back to whichever server happens to be first in the list would test
// one the profile never uses: against an unreachable one that meant a check
// that sat on "Checking..." until it timed out and then reported a failure
// about a proxy nothing was going to use.
func (a *App) primaryProxy() *config.Proxy {
	detach := func(p *config.Proxy) *config.Proxy {
		c := *p
		return &c
	}
	p := a.cfg.Active()
	if p == nil {
		return nil
	}
	if p.DefaultAction == config.ActionProxy {
		if px := a.cfg.FindProxy(p.DefaultProxyID); px != nil {
			return detach(px)
		}
	}
	for _, r := range p.Rules {
		if r.Enabled && r.Action == config.ActionProxy {
			if px := a.cfg.FindProxy(r.ProxyID); px != nil {
				return detach(px)
			}
		}
	}
	return nil
}

func directTransport() *http.Transport {
	return &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		DisableKeepAlives:   true,
	}
}

func proxyTransport(p *config.Proxy) *http.Transport {
	proxy := *p // copy, so a concurrent edit cannot change it mid-request
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			port, err := strconv.Atoi(portStr)
			if err != nil {
				return nil, err
			}
			t := upstream.Target{Port: uint16(port)}
			if ip, err := netip.ParseAddr(host); err == nil {
				t.IP = ip
			} else {
				t.Host = host
			}
			return upstream.Dial(ctx, &proxy, t)
		},
		TLSHandshakeTimeout: 10 * time.Second,
		DisableKeepAlives:   true,
	}
}

// shortErr trims the wrapping so a status line stays readable.
func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i > 0 && len(s)-i < 60 {
		return s[i+2:]
	}
	if len(s) > 70 {
		return s[:70] + "..."
	}
	return s
}
