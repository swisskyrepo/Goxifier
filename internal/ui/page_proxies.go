package ui

import (
	"context"
	"time"

	"gioui.org/layout"

	"goxifier/internal/config"
	"goxifier/internal/upstream"
)

func (a *App) proxiesPage(gtx layout.Context) layout.Dimensions {
	t := a.th

	if a.addProxy.Clicked(gtx) {
		p := config.Proxy{ID: a.cfg.NextProxyID(), Type: config.ProxySOCKS5, Port: 1080}
		a.openModal(newProxyModal(a, p, -1))
	}

	ensureRows(&a.proxyRows, len(a.cfg.Proxies))
	for i := range a.cfg.Proxies {
		rc := &a.proxyRows[i]

		// See the note in page_rules.go: the row-wide clickable overlaps the
		// buttons, so Test would otherwise open the editor as well as run.
		rowClicked := rc.row.Clicked(gtx)
		handled := false

		if rc.extra.Clicked(gtx) {
			handled = true
			go a.testProxy(a.cfg.Proxies[i])
		}
		if rc.remove.Clicked(gtx) {
			handled = true
			idx := i
			p := a.cfg.Proxies[i]
			used := a.rulesUsing(p.ID)
			msg := "Remove " + p.Display() + "?"
			if used > 0 {
				msg += "\n\n" + itoa(used) + " rule(s) still refer to it and will stop working until you point them at another proxy."
			}
			a.openModal(newConfirmModal("Remove proxy", msg, func() {
				if idx < len(a.cfg.Proxies) {
					a.cfg.Proxies = append(a.cfg.Proxies[:idx], a.cfg.Proxies[idx+1:]...)
					a.save()
				}
			}))
		}
		if rc.edit.Clicked(gtx) || (!handled && rowClicked) {
			a.openModal(newProxyModal(a, a.cfg.Proxies[i], i))
		}
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(a.header("Proxy servers", "SOCKS5, SOCKS4/4a and HTTPS CONNECT are supported. Rules point at these by name.",
			t.iconAction(&a.addProxy, iconAdd, btnPrimary, "Add proxy"),
		)),
		spacer(18),
		layout.Flexed(1, a.scrollable(pageProxies, len(a.cfg.Proxies), func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Inset{Bottom: 10, Right: 8}.Layout(gtx, a.proxyRow(i))
		})),
	)
}

func (a *App) proxyRow(i int) layout.Widget {
	t := a.th
	p := a.cfg.Proxies[i]
	rc := &a.proxyRows[i]

	return func(gtx layout.Context) layout.Dimensions {
		bg := t.C.Surface
		if rc.row.Hovered() {
			bg = t.C.SurfaceAlt
		}
		a.mu.Lock()
		status := a.proxyTest[p.ID]
		a.mu.Unlock()

		return rc.row.Layout(gtx, background(bg, 11, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 16, Bottom: 16, Left: 18, Right: 12}.Layout(gtx,
				func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							name := p.Label
							if name == "" {
								name = p.Address()
							}
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
										layout.Rigid(t.strong(name).Layout),
										hspacer(10),
										layout.Rigid(t.badge(p.Type.String(), t.C.Blue)),
									)
								}),
								spacer(6),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									detail := p.Address()
									if p.Username != "" {
										detail += "  ·  user " + p.Username
									} else {
										detail += "  ·  no authentication"
									}
									return t.muted(detail).Layout(gtx)
								}),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									if status == "" {
										return layout.Dimensions{}
									}
									col := t.C.Green
									if status[0] == '!' {
										col, status = t.C.Danger, status[1:]
									}
									return layout.Inset{Top: 7}.Layout(gtx, t.text(12, col, status).Layout)
								}),
							)
						}),
						hspacer(12),
						layout.Rigid(t.iconAction(&rc.extra, iconProbe, btnGhost, "Test")),
						hspacer(6),
						layout.Rigid(t.iconButton(&rc.edit, iconEdit, t.C.TextMuted)),
						layout.Rigid(t.iconButton(&rc.remove, iconDelete, t.C.Danger)),
					)
				})
		}))
	}
}

// testProxy opens a real tunnel through the server and reports the outcome on
// the row. The check runs from this process, which the engine never
// intercepts, so it measures the proxy rather than the rules.
func (a *App) testProxy(p config.Proxy) {
	a.setTest(p.ID, "Testing...")
	ctx, cancel := context.WithTimeout(context.Background(), upstream.DialTimeout)
	defer cancel()

	start := time.Now()
	conn, err := upstream.Dial(ctx, &p, upstream.Target{Host: "example.com", Port: 80})
	if err != nil {
		a.setTest(p.ID, "!"+shortErr(err))
		return
	}
	conn.Close()
	a.setTest(p.ID, "Reachable, handshake took "+time.Since(start).Round(time.Millisecond).String())
}

func (a *App) setTest(id, msg string) {
	a.mu.Lock()
	if a.proxyTest == nil {
		a.proxyTest = map[string]string{}
	}
	a.proxyTest[id] = msg
	a.mu.Unlock()
	a.invalidate()
}

func (a *App) rulesUsing(id string) int {
	n := 0
	for i := range a.cfg.Profiles {
		p := &a.cfg.Profiles[i]
		if p.DefaultAction == config.ActionProxy && p.DefaultProxyID == id {
			n++
		}
		for _, r := range p.Rules {
			if r.Action == config.ActionProxy && r.ProxyID == id {
				n++
			}
		}
	}
	return n
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
