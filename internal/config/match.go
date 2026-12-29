package config

import (
	"net/netip"
	"strconv"
	"strings"
)

// ConnInfo describes a connection attempt that needs a routing decision.
type ConnInfo struct {
	PID  uint32
	Exe  string // full image path, may be empty if it could not be read
	Base string // executable file name
	// AncestorPIDs and AncestorNames describe the parent chain, oldest last.
	// They are only populated when the active profile needs them.
	AncestorPIDs  []uint32
	AncestorNames []string

	DstIP   netip.Addr
	DstPort uint16
	Host    string // destination hostname when known from DNS
}

// Decision is the outcome of evaluating a profile against a connection.
type Decision struct {
	Action  Action
	ProxyID string
	Rule    string // name of the rule that matched, "Default" for the fallback
}

type portRange struct{ lo, hi uint16 }

type hostMatcher struct {
	prefix  netip.Prefix
	isCIDR  bool
	addr    netip.Addr
	isAddr  bool
	pattern string
}

type appMatcher struct {
	pid     uint32
	isPID   bool
	pattern string
	hasPath bool // pattern contains a separator, so match the full path
}

type compiledRule struct {
	rule  *Rule
	apps  []appMatcher
	hosts []hostMatcher
	ports []portRange
}

// Matcher is a profile compiled into a form the engine can evaluate per
// connection without reparsing strings.
type Matcher struct {
	rules       []compiledRule
	defAction   Action
	defProxyID  string
	needsParent bool
}

// Compile turns a profile into an evaluator. A nil profile yields a matcher
// that sends everything direct.
func Compile(p *Profile) *Matcher {
	m := &Matcher{defAction: ActionDirect}
	if p == nil {
		return m
	}
	m.defAction = p.DefaultAction
	m.defProxyID = p.DefaultProxyID
	for i := range p.Rules {
		r := &p.Rules[i]
		if !r.Enabled {
			continue
		}
		cr := compiledRule{rule: r}
		for _, a := range splitList(r.Applications) {
			cr.apps = append(cr.apps, compileApp(a))
		}
		for _, h := range splitList(r.TargetHosts) {
			cr.hosts = append(cr.hosts, compileHost(h))
		}
		cr.ports = parsePorts(r.Ports)
		if r.MatchChildren && len(cr.apps) > 0 {
			m.needsParent = true
		}
		m.rules = append(m.rules, cr)
	}
	return m
}

// NeedsAncestors reports whether any active rule matches child processes, in
// which case the engine must walk the parent chain before calling Match.
func (m *Matcher) NeedsAncestors() bool { return m.needsParent }

// Match evaluates the rules in order and returns the first hit, falling back
// to the profile's default action.
func (m *Matcher) Match(ci *ConnInfo) Decision {
	for i := range m.rules {
		cr := &m.rules[i]
		if !matchApps(cr, ci) {
			continue
		}
		if !matchHosts(cr.hosts, ci) {
			continue
		}
		if !matchPorts(cr.ports, ci.DstPort) {
			continue
		}
		return Decision{Action: cr.rule.Action, ProxyID: cr.rule.ProxyID, Rule: cr.rule.Name}
	}
	return Decision{Action: m.defAction, ProxyID: m.defProxyID, Rule: "Default"}
}

// splitList flattens entries, allowing a single field to hold several
// semicolon or comma separated patterns.
func splitList(in []string) []string {
	var out []string
	for _, s := range in {
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == ',' }) {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func compileApp(s string) appMatcher {
	if rest, ok := cutPrefixFold(s, "pid:"); ok {
		if n, err := strconv.ParseUint(strings.TrimSpace(rest), 10, 32); err == nil {
			return appMatcher{pid: uint32(n), isPID: true}
		}
	}
	return appMatcher{
		pattern: strings.ToLower(s),
		hasPath: strings.ContainsAny(s, `\/`),
	}
}

func compileHost(s string) hostMatcher {
	if strings.Contains(s, "/") {
		if p, err := netip.ParsePrefix(s); err == nil {
			return hostMatcher{prefix: p, isCIDR: true}
		}
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return hostMatcher{addr: a, isAddr: true}
	}
	return hostMatcher{pattern: strings.ToLower(s)}
}

func parsePorts(s string) []portRange {
	var out []portRange
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			l, err1 := strconv.ParseUint(strings.TrimSpace(lo), 10, 16)
			h, err2 := strconv.ParseUint(strings.TrimSpace(hi), 10, 16)
			if err1 == nil && err2 == nil {
				if l > h {
					l, h = h, l
				}
				out = append(out, portRange{uint16(l), uint16(h)})
			}
			continue
		}
		if v, err := strconv.ParseUint(part, 10, 16); err == nil {
			out = append(out, portRange{uint16(v), uint16(v)})
		}
	}
	return out
}

func matchApps(cr *compiledRule, ci *ConnInfo) bool {
	if len(cr.apps) == 0 {
		return true
	}
	if matchAppList(cr.apps, ci.PID, ci.Exe, ci.Base) {
		return true
	}
	if !cr.rule.MatchChildren {
		return false
	}
	for i, name := range ci.AncestorNames {
		var pid uint32
		if i < len(ci.AncestorPIDs) {
			pid = ci.AncestorPIDs[i]
		}
		if matchAppList(cr.apps, pid, name, baseName(name)) {
			return true
		}
	}
	return false
}

func matchAppList(apps []appMatcher, pid uint32, exe, base string) bool {
	lowExe := strings.ToLower(exe)
	lowBase := strings.ToLower(base)
	for _, a := range apps {
		if a.isPID {
			if a.pid == pid {
				return true
			}
			continue
		}
		if a.pattern == "*" {
			return true
		}
		if a.hasPath {
			if wildcardMatch(a.pattern, lowExe) {
				return true
			}
			continue
		}
		if wildcardMatch(a.pattern, lowBase) {
			return true
		}
	}
	return false
}

func matchHosts(hosts []hostMatcher, ci *ConnInfo) bool {
	if len(hosts) == 0 {
		return true
	}
	ipStr := ""
	if ci.DstIP.IsValid() {
		ipStr = ci.DstIP.String()
	}
	host := strings.ToLower(ci.Host)
	for _, h := range hosts {
		switch {
		case h.isCIDR:
			if ci.DstIP.IsValid() && h.prefix.Contains(unmap(ci.DstIP)) {
				return true
			}
		case h.isAddr:
			if ci.DstIP.IsValid() && unmap(ci.DstIP) == unmap(h.addr) {
				return true
			}
		default:
			if h.pattern == "*" {
				return true
			}
			if h.pattern == "localhost" && ci.DstIP.IsValid() && ci.DstIP.IsLoopback() {
				return true
			}
			if ipStr != "" && wildcardMatch(h.pattern, ipStr) {
				return true
			}
			if host != "" && wildcardMatch(h.pattern, host) {
				return true
			}
		}
	}
	return false
}

func matchPorts(ports []portRange, p uint16) bool {
	if len(ports) == 0 {
		return true
	}
	for _, r := range ports {
		if p >= r.lo && p <= r.hi {
			return true
		}
	}
	return false
}

// unmap collapses IPv4-mapped IPv6 addresses so that a v4 rule matches a
// connection reported in v6 form and vice versa.
func unmap(a netip.Addr) netip.Addr { return a.Unmap() }

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `\/`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

// wildcardMatch reports whether s matches pattern, where '*' stands for any
// run of characters and '?' for exactly one. Both arguments are expected to
// already be lower-cased.
func wildcardMatch(pattern, s string) bool {
	var (
		p, i       int
		star       = -1
		starMatch  int
		plen, slen = len(pattern), len(s)
	)
	for i < slen {
		switch {
		case p < plen && (pattern[p] == '?' || pattern[p] == s[i]):
			p++
			i++
		case p < plen && pattern[p] == '*':
			star = p
			starMatch = i
			p++
		case star >= 0:
			p = star + 1
			starMatch++
			i = starMatch
		default:
			return false
		}
	}
	for p < plen && pattern[p] == '*' {
		p++
	}
	return p == plen
}
