package ui

import (
	"image"
	"sort"
	"strconv"
	"strings"

	"gioui.org/layout"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"goxifier/internal/config"
	"goxifier/internal/winsys"
)

// dialog is the common frame every modal uses.
func (a *App) dialog(gtx layout.Context, title, subtitle string, body layout.Widget, actions ...layout.Widget) layout.Dimensions {
	t := a.th
	children := []layout.FlexChild{
		layout.Rigid(t.title(title).Layout),
	}
	if subtitle != "" {
		children = append(children, spacer(6), layout.Rigid(t.muted(subtitle).Layout))
	}
	children = append(children,
		spacer(18),
		layout.Flexed(1, body),
		spacer(20),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			row := []layout.FlexChild{layout.Flexed(1, layout.Spacer{}.Layout)}
			for i, w := range actions {
				if i > 0 {
					row = append(row, hspacer(10))
				}
				row = append(row, layout.Rigid(w))
			}
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, row...)
		}),
	)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// ----------------------------------------------------------- notice/confirm ---

type noticeModal struct {
	title, body string
	ok          widget.Clickable
}

func newNoticeModal(title, body string) *noticeModal {
	return &noticeModal{title: title, body: body}
}

func (m *noticeModal) layout(gtx layout.Context, a *App) layout.Dimensions {
	if m.ok.Clicked(gtx) {
		a.closeModal()
		return layout.Dimensions{}
	}
	return a.dialog(gtx, m.title, "",
		func(gtx layout.Context) layout.Dimensions {
			return a.th.body(m.body).Layout(gtx)
		},
		a.th.button(&m.ok, btnPrimary, "OK"),
	)
}

type confirmModal struct {
	title, body    string
	confirm, abort widget.Clickable
	action         func()
}

func newConfirmModal(title, body string, action func()) *confirmModal {
	return &confirmModal{title: title, body: body, action: action}
}

func (m *confirmModal) layout(gtx layout.Context, a *App) layout.Dimensions {
	if m.abort.Clicked(gtx) {
		a.closeModal()
		return layout.Dimensions{}
	}
	if m.confirm.Clicked(gtx) {
		m.action()
		a.closeModal()
		return layout.Dimensions{}
	}
	return a.dialog(gtx, m.title, "",
		func(gtx layout.Context) layout.Dimensions {
			return a.th.body(m.body).Layout(gtx)
		},
		a.th.button(&m.abort, btnGhost, "Cancel"),
		a.th.button(&m.confirm, btnDanger, "Remove"),
	)
}

// ------------------------------------------------------------- proxy picker ---

type proxyPickModal struct {
	clicks   []widget.Clickable
	cancel   widget.Clickable
	selected string
	onPick   func(string)
}

func newProxyPickModal(a *App, current string, onPick func(string)) *proxyPickModal {
	return &proxyPickModal{
		clicks:   make([]widget.Clickable, len(a.cfg.Proxies)),
		selected: current,
		onPick:   onPick,
	}
}

func (m *proxyPickModal) layout(gtx layout.Context, a *App) layout.Dimensions {
	if m.cancel.Clicked(gtx) {
		a.closeModal()
		return layout.Dimensions{}
	}
	for i := range m.clicks {
		if m.clicks[i].Clicked(gtx) {
			m.onPick(a.cfg.Proxies[i].ID)
			a.closeModal()
			return layout.Dimensions{}
		}
	}
	return a.dialog(gtx, "Choose a proxy", "",
		func(gtx layout.Context) layout.Dimensions {
			return a.proxyChoiceList(gtx, m.clicks, m.selected)
		},
		a.th.button(&m.cancel, btnGhost, "Cancel"),
	)
}

// proxyChoiceList renders the selectable proxy rows shared by the picker and
// the rule editor.
func (a *App) proxyChoiceList(gtx layout.Context, clicks []widget.Clickable, selected string) layout.Dimensions {
	t := a.th
	children := make([]layout.FlexChild, 0, len(a.cfg.Proxies)*2)
	for i := range a.cfg.Proxies {
		i := i
		p := a.cfg.Proxies[i]
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			on := p.ID == selected
			bg := t.C.SurfaceAlt
			if on {
				bg = alpha(t.C.Accent, 0x22)
			} else if clicks[i].Hovered() {
				bg = lighten(t.C.SurfaceAlt, 10)
			}
			return clicks[i].Layout(gtx, background(bg, 9, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: 12, Bottom: 12, Left: 14, Right: 14}.Layout(gtx,
					func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
								name := p.Label
								if name == "" {
									name = p.Address()
								}
								return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
									layout.Rigid(t.strong(name).Layout),
									spacer(3),
									layout.Rigid(t.muted(p.Type.String()+"  ·  "+p.Address()).Layout),
								)
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if !on {
									return layout.Dimensions{}
								}
								sz := gtx.Dp(18)
								gtx.Constraints = layout.Exact(image.Pt(sz, sz))
								return iconCheck.Layout(gtx, t.C.Accent)
							}),
						)
					})
			}))
		}))
		children = append(children, spacer(8))
	}
	if len(children) == 0 {
		return t.muted("No proxy servers are configured yet.").Layout(gtx)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// -------------------------------------------------------------- rule editor ---

type ruleModal struct {
	index int // -1 for a new rule
	base  config.Rule

	name, apps, hosts, ports widget.Editor
	children, enabled        widget.Bool
	action                   *segment
	proxyID                  string
	proxyClicks              []widget.Clickable

	addProc, save, cancel widget.Clickable
	list                  widget.List
	picker                *procPicker
}

func newRuleModal(a *App, r config.Rule, index int) *ruleModal {
	m := &ruleModal{index: index, base: r, proxyID: r.ProxyID}
	m.list.Axis = layout.Vertical

	m.name.SingleLine = true
	m.name.SetText(r.Name)
	m.apps.SingleLine = true
	m.apps.SetText(strings.Join(r.Applications, "; "))
	m.hosts.SingleLine = true
	m.hosts.SetText(strings.Join(r.TargetHosts, "; "))
	m.ports.SingleLine = true
	m.ports.SetText(r.Ports)

	m.children.Value = r.MatchChildren
	m.enabled.Value = r.Enabled

	names := make([]string, len(config.AllActions))
	idx := 0
	for i, act := range config.AllActions {
		names[i] = act.String()
		if act == r.Action {
			idx = i
		}
	}
	m.action = newSegment(names, idx)
	m.proxyClicks = make([]widget.Clickable, len(a.cfg.Proxies))
	if m.proxyID == "" && len(a.cfg.Proxies) > 0 {
		m.proxyID = a.cfg.Proxies[0].ID
	}
	return m
}

func splitField(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ";") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (m *ruleModal) layout(gtx layout.Context, a *App) layout.Dimensions {
	if m.picker != nil {
		return m.picker.layout(gtx, a, m)
	}
	t := a.th

	m.action.update(gtx)
	for i := range m.proxyClicks {
		if m.proxyClicks[i].Clicked(gtx) {
			m.proxyID = a.cfg.Proxies[i].ID
		}
	}
	if m.addProc.Clicked(gtx) {
		m.picker = newProcPicker()
	}
	if m.cancel.Clicked(gtx) {
		a.closeModal()
		return layout.Dimensions{}
	}
	if m.save.Clicked(gtx) {
		r := m.base
		r.Name = strings.TrimSpace(m.name.Text())
		if r.Name == "" {
			r.Name = "Unnamed rule"
		}
		r.Applications = splitField(m.apps.Text())
		r.TargetHosts = splitField(m.hosts.Text())
		r.Ports = strings.TrimSpace(m.ports.Text())
		r.MatchChildren = m.children.Value
		r.Enabled = m.enabled.Value
		r.Action = config.AllActions[m.action.index]
		if r.Action == config.ActionProxy {
			r.ProxyID = m.proxyID
		} else {
			r.ProxyID = ""
		}

		p := a.cfg.Active()
		if p != nil {
			if m.index < 0 {
				p.Rules = append(p.Rules, r)
			} else if m.index < len(p.Rules) {
				p.Rules[m.index] = r
			}
			a.save()
		}
		a.closeModal()
		return layout.Dimensions{}
	}

	title := "Edit rule"
	if m.index < 0 {
		title = "New rule"
	}

	body := func(gtx layout.Context) layout.Dimensions {
		l := material.List(t.Theme, &m.list)
		l.AnchorStrategy = material.Overlay
		return l.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
			return layout.Inset{Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(t.field(&m.name, "Name", "What this rule is for")),
					spacer(14),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Alignment: layout.End}.Layout(gtx,
							layout.Flexed(1, t.field(&m.apps, "Applications",
								"firefox.exe; C:\\Tools\\*.exe; pid:1234")),
							hspacer(10),
							layout.Rigid(t.button(&m.addProc, btnGhost, "Add process...")),
						)
					}),
					layout.Rigid(t.toggleRow(&m.children, "Also match processes started by these applications",
						"What makes a command run from a matched shell get proxied too.")),
					spacer(6),
					// Hosts and ports share a line: they are the two halves of
					// the same question, and ports never needs much room.
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{}.Layout(gtx,
							layout.Flexed(2.2, t.field(&m.hosts, "Target hosts", "10.0.0.0/8; *.example.com")),
							hspacer(12),
							layout.Flexed(1, t.field(&m.ports, "Target ports", "80,443,8000-8100")),
						)
					}),
					spacer(18),
					layout.Rigid(t.eyebrow("Action").Layout),
					spacer(8),
					layout.Rigid(t.segment(m.action)),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if config.AllActions[m.action.index] != config.ActionProxy {
							return layout.Dimensions{}
						}
						return layout.Inset{Top: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(t.eyebrow("Through which proxy").Layout),
								spacer(8),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									return a.proxyChoiceList(gtx, m.proxyClicks, m.proxyID)
								}),
							)
						})
					}),
					layout.Rigid(t.toggleRow(&m.enabled, "Rule is enabled", "")),
				)
			})
		})
	}

	return a.dialog(gtx, title,
		"A connection matches only when the application, the host and the port all match. Leave a field empty to match anything.",
		body,
		t.button(&m.cancel, btnGhost, "Cancel"),
		t.button(&m.save, btnPrimary, "Save rule"),
	)
}

// ----------------------------------------------------------- process picker ---

type procPicker struct {
	items    []winsys.Info
	clicks   []widget.Clickable
	selected map[int]bool
	byPID    widget.Bool
	add      widget.Clickable
	cancel   widget.Clickable
	list     widget.List
}

func newProcPicker() *procPicker {
	items := winsys.ListProcesses()
	sort.Slice(items, func(i, j int) bool {
		if strings.EqualFold(items[i].Name, items[j].Name) {
			return items[i].PID < items[j].PID
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	p := &procPicker{items: items, selected: map[int]bool{}}
	p.clicks = make([]widget.Clickable, len(items))
	p.list.Axis = layout.Vertical
	return p
}

func (p *procPicker) layout(gtx layout.Context, a *App, owner *ruleModal) layout.Dimensions {
	t := a.th
	for i := range p.clicks {
		if p.clicks[i].Clicked(gtx) {
			p.selected[i] = !p.selected[i]
		}
	}
	if p.cancel.Clicked(gtx) {
		owner.picker = nil
		return layout.Dimensions{}
	}
	if p.add.Clicked(gtx) {
		var added []string
		seen := map[string]bool{}
		for _, s := range splitField(owner.apps.Text()) {
			seen[strings.ToLower(s)] = true
			added = append(added, s)
		}
		for i, on := range p.selected {
			if !on || i >= len(p.items) {
				continue
			}
			entry := p.items[i].Name
			if p.byPID.Value {
				entry = "pid:" + strconv.FormatUint(uint64(p.items[i].PID), 10)
			}
			if !seen[strings.ToLower(entry)] {
				seen[strings.ToLower(entry)] = true
				added = append(added, entry)
			}
		}
		owner.apps.SetText(strings.Join(added, "; "))
		owner.picker = nil
		return layout.Dimensions{}
	}

	body := func(gtx layout.Context) layout.Dimensions {
		l := material.List(t.Theme, &p.list)
		l.AnchorStrategy = material.Overlay
		return l.Layout(gtx, len(p.items), func(gtx layout.Context, i int) layout.Dimensions {
			it := p.items[i]
			on := p.selected[i]
			bg := t.C.SurfaceAlt
			if on {
				bg = alpha(t.C.Accent, 0x22)
			} else if p.clicks[i].Hovered() {
				bg = lighten(t.C.SurfaceAlt, 10)
			}
			return layout.Inset{Bottom: 6, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return p.clicks[i].Layout(gtx, background(bg, 8, func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: 10, Bottom: 10, Left: 12, Right: 12}.Layout(gtx,
						func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
								layout.Flexed(1, t.body(it.Name).Layout),
								layout.Rigid(t.muted("pid "+strconv.FormatUint(uint64(it.PID), 10)).Layout),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									if !on {
										return layout.Dimensions{}
									}
									return layout.Inset{Left: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
										sz := gtx.Dp(18)
										gtx.Constraints = layout.Exact(image.Pt(sz, sz))
										return iconCheck.Layout(gtx, t.C.Accent)
									})
								}),
							)
						})
				}))
			})
		})
	}

	return a.dialog(gtx, "Select applications",
		"Pick one or more running processes. They are added to the rule's application list.",
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Flexed(1, body),
				layout.Rigid(t.toggleRow(&p.byPID, "Match the selected process id only",
					"Otherwise every process with the same executable name matches.")),
			)
		},
		t.button(&p.cancel, btnGhost, "Back"),
		t.button(&p.add, btnPrimary, "Add"),
	)
}

// ------------------------------------------------------------- proxy editor ---

type proxyModal struct {
	index int // -1 for a new server
	base  config.Proxy

	label, host, port, user, pass widget.Editor
	// agent is the user agent sent on the CONNECT request, for HTTP proxies
	// that look at it.
	agent widget.Editor
	kind  *segment
	// socks4a switches on the extension that lets a SOCKS4 proxy be given a
	// host name. It is a property of the server rather than a preference, and
	// the row says so.
	socks4a widget.Bool
	// auth is how to authenticate to an HTTP CONNECT proxy. The SOCKS
	// protocols have their own arrangements, so it is only shown for HTTPS.
	auth               *segment
	save, cancel, test widget.Clickable
	// showPass reveals the password while it is being checked over.
	showPass widget.Clickable
	status   string
	list     widget.List
}

func newProxyModal(a *App, p config.Proxy, index int) *proxyModal {
	m := &proxyModal{index: index, base: p}
	m.list.Axis = layout.Vertical
	for _, e := range []*widget.Editor{&m.label, &m.host, &m.port, &m.user, &m.pass} {
		e.SingleLine = true
	}
	m.label.SetText(p.Label)
	m.host.SetText(p.Host)
	m.port.SetText(strconv.Itoa(p.Port))
	m.user.SetText(p.Username)
	m.pass.SetText(p.Password)
	m.pass.Mask = secretMask

	// 4a is picked as SOCKS4 with the extension switched on, so a proxy saved
	// as 4a opens on SOCKS4 with the box ticked.
	picked := p.Type
	if picked == config.ProxySOCKS4A {
		picked = config.ProxySOCKS4
		m.socks4a.Value = true
	}
	names := make([]string, len(pickerTypes))
	idx := 0
	for i, ty := range pickerTypes {
		names[i] = ty.String()
		if ty == picked {
			idx = i
		}
	}
	m.kind = newSegment(names, idx)

	m.agent.SingleLine = true
	m.agent.SetText(p.UserAgent)

	authNames := make([]string, len(config.AllProxyAuths))
	authIdx := 0
	for i, a := range config.AllProxyAuths {
		authNames[i] = a.String()
		if a == p.Auth {
			authIdx = i
		}
	}
	m.auth = newSegment(authNames, authIdx)
	return m
}

// pickerTypes are the protocols offered as a choice. SOCKS4a is not among
// them: it is the same protocol as SOCKS4 with one convention added, so it is
// chosen by switching that convention on rather than by picking a fourth
// entry that looks unrelated to the third.
var pickerTypes = []config.ProxyType{config.ProxySOCKS5, config.ProxySOCKS4, config.ProxyHTTPS}

// selectedType is the protocol the form currently describes, which is where
// the picker and the extension switch come back together.
func (m *proxyModal) selectedType() config.ProxyType {
	kind := pickerTypes[m.kind.index]
	if kind == config.ProxySOCKS4 && m.socks4a.Value {
		return config.ProxySOCKS4A
	}
	return kind
}

// userLabel names the first credential field for what the chosen protocol
// actually does with it.
func (m *proxyModal) userLabel() string {
	switch m.selectedType() {
	case config.ProxySOCKS4, config.ProxySOCKS4A:
		return "User ID"
	default:
		return "Username"
	}
}

// credentialNote says what the field above it is, and what is missing beside
// it, for a protocol whose one credential-shaped field is not a credential.
func (m *proxyModal) credentialNote() string {
	if m.selectedType().UsesPassword() {
		return ""
	}
	return "The user id is sent for the server's identd check, which is not authentication. " +
		"SOCKS4 has no password at all, which is why there is no box for one; a proxy that " +
		"needs credentials needs SOCKS5 or HTTPS."
}

// authNote says what the chosen scheme will do, since the difference between
// them is mostly about which account ends up being used.
func (m *proxyModal) authNote() string {
	switch config.AllProxyAuths[m.auth.index] {
	case config.ProxyAuthBasic:
		return "The user name and password, sent before the proxy asks for them."
	case config.ProxyAuthNegotiate:
		return "Kerberos where the proxy supports it, NTLM where it does not. " +
			"Leave the credentials empty to authenticate as the Windows account Goxifier is running under."
	case config.ProxyAuthKerberos:
		return "Kerberos only, which fails rather than falling back. It needs the proxy's service principal " +
			"name, so a proxy given as an address rather than a host name will not work."
	case config.ProxyAuthNTLM:
		return "NTLM, carried out by Windows. Leave the credentials empty to authenticate as the account " +
			"Goxifier is running under."
	default:
		return "Basic when credentials are set, otherwise whichever scheme the proxy asks for and this build can speak."
	}
}

// collect validates the form and returns the proxy it describes.
func (m *proxyModal) collect() (config.Proxy, string) {
	out := m.base
	out.Label = strings.TrimSpace(m.label.Text())
	out.Host = strings.TrimSpace(m.host.Text())
	out.Username = strings.TrimSpace(m.user.Text())
	out.Password = m.pass.Text()
	out.Type = m.selectedType()
	// A protocol with no password must not carry one in the file. The editor
	// keeps what was typed for as long as the dialog is open, so switching to
	// SOCKS4 and back does not lose it; saving as SOCKS4 does, which is what
	// saying "this server is SOCKS4" means.
	if !out.Type.UsesPassword() {
		out.Password = ""
	}
	// Both belong to HTTP CONNECT. Kept off anything else rather than saved
	// and ignored, so the file says what is actually in effect.
	out.Auth, out.UserAgent = config.ProxyAuthAuto, ""
	if out.Type == config.ProxyHTTPS {
		out.Auth = config.AllProxyAuths[m.auth.index]
		out.UserAgent = strings.TrimSpace(m.agent.Text())
	}
	if out.Host == "" {
		return out, "Enter the proxy server address."
	}
	port, err := strconv.Atoi(strings.TrimSpace(m.port.Text()))
	if err != nil || port < 1 || port > 65535 {
		return out, "Enter a port between 1 and 65535."
	}
	out.Port = port
	return out, ""
}

func (m *proxyModal) layout(gtx layout.Context, a *App) layout.Dimensions {
	t := a.th
	m.kind.update(gtx)
	m.auth.update(gtx)

	if m.cancel.Clicked(gtx) {
		a.closeModal()
		return layout.Dimensions{}
	}
	if m.test.Clicked(gtx) {
		p, problem := m.collect()
		if problem != "" {
			m.status = "!" + problem
		} else {
			m.status = "Testing..."
			go func() {
				a.testProxy(p)
				a.mu.Lock()
				s := a.proxyTest[p.ID]
				a.mu.Unlock()
				m.status = s
				a.invalidate()
			}()
		}
	}
	if m.save.Clicked(gtx) {
		p, problem := m.collect()
		if problem != "" {
			m.status = "!" + problem
		} else {
			if m.index < 0 {
				a.cfg.Proxies = append(a.cfg.Proxies, p)
			} else if m.index < len(a.cfg.Proxies) {
				a.cfg.Proxies[m.index] = p
			}
			a.save()
			a.closeModal()
			return layout.Dimensions{}
		}
	}

	title := "Edit proxy server"
	if m.index < 0 {
		title = "New proxy server"
	}

	body := func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(t.field(&m.label, "Name", "How this server appears in rules")),
			spacer(16),
			layout.Rigid(t.eyebrow("Protocol").Layout),
			spacer(8),
			layout.Rigid(t.segment(m.kind)),
			// The extension belongs to SOCKS4 and appears with it.
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if pickerTypes[m.kind.index] != config.ProxySOCKS4 {
					return layout.Dimensions{}
				}
				return t.toggleRow(&m.socks4a,
					"SOCKS4a extension: let the proxy resolve host names",
					"Only for a server that implements it. One that does not reads the marker "+
						"address the extension uses as the destination and connects to it.")(gtx)
			}),
			spacer(16),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(2.2, t.field(&m.host, "Address", "127.0.0.1")),
					hspacer(12),
					layout.Flexed(1, t.field(&m.port, "Port", "1080")),
				)
			}),
			spacer(16),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				// No password box for a protocol with nowhere to put one. A
				// disabled field, or a field beside a note explaining that it
				// does nothing, would both be worse than its absence.
				if !m.selectedType().UsesPassword() {
					return t.field(&m.user, m.userLabel(), "leave empty if not required")(gtx)
				}
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, t.field(&m.user, m.userLabel(), "leave empty if not required")),
					hspacer(12),
					layout.Flexed(1, t.secretField(&m.pass, &m.showPass, "Password", "")),
				)
			}),
			// SOCKS4 and 4a have no password field in the protocol at all, and
			// what they do carry is not a credential. Saying so beats leaving
			// someone to wonder why the password they typed changed nothing.
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				note := m.credentialNote()
				if note == "" {
					return layout.Dimensions{}
				}
				return layout.Inset{Top: 8}.Layout(gtx, t.text(12, t.C.Amber, note).Layout)
			}),
			// Authentication and the user agent are HTTP CONNECT's alone.
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if m.selectedType() != config.ProxyHTTPS {
					return layout.Dimensions{}
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					spacer(16),
					layout.Rigid(t.eyebrow("Authentication").Layout),
					spacer(8),
					layout.Rigid(t.segment(m.auth)),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 8}.Layout(gtx,
							t.muted(m.authNote()).Layout)
					}),
					spacer(16),
					// The hint shows what is sent when the box is left empty,
					// so the default is visible rather than something to be
					// found out from the documentation.
					layout.Rigid(t.field(&m.agent, "User agent", config.DefaultUserAgent)),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 8}.Layout(gtx, t.muted(
							"Sent on the CONNECT request, so it reaches the proxy and nothing else. "+
								"The tunnel that follows is opaque, so this does not change the user agent "+
								"the proxied application sends.").Layout)
					}),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if m.status == "" {
					return layout.Dimensions{}
				}
				msg, col := m.status, t.C.Green
				if msg[0] == '!' {
					msg, col = msg[1:], t.C.Danger
				}
				return layout.Inset{Top: 16}.Layout(gtx, t.text(13, col, msg).Layout)
			}),
		)
	}

	return a.dialog(gtx, title, "",
		body,
		t.button(&m.test, btnGhost, "Test"),
		t.button(&m.cancel, btnGhost, "Cancel"),
		t.button(&m.save, btnPrimary, "Save"),
	)
}
