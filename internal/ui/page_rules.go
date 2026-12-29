package ui

import (
	"image/color"
	"strconv"
	"strings"

	"gioui.org/layout"

	"goxifier/internal/config"
)

func (a *App) actionColor(act config.Action) color.NRGBA {
	switch act {
	case config.ActionProxy:
		return a.th.C.Green
	case config.ActionBlock:
		return a.th.C.Danger
	default:
		return a.th.C.Blue
	}
}

// actionLabel renders a rule's action plus, for Proxy, the server it uses.
func (a *App) actionLabel(act config.Action, proxyID string) string {
	if act != config.ActionProxy {
		return act.String()
	}
	if p := a.cfg.FindProxy(proxyID); p != nil {
		name := p.Label
		if name == "" {
			name = p.Address()
		}
		return "Proxy · " + truncate(name, 22)
	}
	return "Proxy · missing"
}

func (a *App) rulesPage(gtx layout.Context) layout.Dimensions {
	t := a.th
	prof := a.cfg.Active()

	if a.manageProfiles.Clicked(gtx) {
		a.openModal(newProfileModal(a))
	}
	if a.addRule.Clicked(gtx) {
		if len(a.cfg.Proxies) == 0 {
			a.openModal(newNoticeModal("No proxy servers",
				"Add a proxy server first, on the Proxies page, then come back and create a rule."))
		} else if prof != nil {
			r := config.Rule{Enabled: true, Action: config.ActionProxy, ProxyID: a.cfg.Proxies[0].ID}
			a.openModal(newRuleModal(a, r, -1))
		}
	}

	if prof == nil {
		return a.header("Rules", "No profile is selected.")(gtx)
	}

	ensureRows(&a.ruleRows, len(prof.Rules))
	for i := range prof.Rules {
		rc := &a.ruleRows[i]

		// The row-wide clickable covers the buttons drawn inside it, and Gio
		// delivers a press to every handler under the pointer. Without this
		// guard, pressing a button would also count as a click on the row:
		// reordering would open the editor on the pre-swap rule, which then
		// wrote the old rule back over the swap when it was saved. Every
		// clickable still has to be drained each frame, so the row is read
		// first and only acted on if no button claimed the press.
		rowClicked := rc.row.Clicked(gtx)
		handled := false

		if rc.toggle.Clicked(gtx) {
			handled = true
			prof.Rules[i].Enabled = !prof.Rules[i].Enabled
			a.save()
		}
		if rc.up.Clicked(gtx) {
			handled = true
			if i > 0 {
				prof.Rules[i], prof.Rules[i-1] = prof.Rules[i-1], prof.Rules[i]
				a.save()
			}
		}
		if rc.down.Clicked(gtx) {
			handled = true
			if i < len(prof.Rules)-1 {
				prof.Rules[i], prof.Rules[i+1] = prof.Rules[i+1], prof.Rules[i]
				a.save()
			}
		}
		if rc.remove.Clicked(gtx) {
			handled = true
			idx := i
			name := prof.Rules[i].Name
			a.openModal(newConfirmModal("Remove rule",
				"Remove the rule \""+name+"\"? This cannot be undone.", func() {
					p := a.cfg.Active()
					if p != nil && idx < len(p.Rules) {
						p.Rules = append(p.Rules[:idx], p.Rules[idx+1:]...)
						a.save()
					}
				}))
		}
		if rc.edit.Clicked(gtx) || (!handled && rowClicked) {
			a.openModal(newRuleModal(a, prof.Rules[i], i))
		}
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(a.header("Rules", "Evaluated top to bottom. The first rule whose application, host and port all match decides the connection.",
			// Named after the profile these rules belong to, so the page always
			// says which one is being edited. Opens the profile manager.
			t.button(&a.manageProfiles, btnAmber, truncate(prof.Name, 30)),
			t.iconAction(&a.addRule, iconAdd, btnPrimary, "Add rule"),
		)),
		spacer(18),
		layout.Rigid(a.defaultActionCard(prof)),
		spacer(14),
		layout.Flexed(1, a.scrollable(pageRules, len(prof.Rules), func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Inset{Bottom: 10, Right: 8}.Layout(gtx, a.ruleRow(prof, i))
		})),
	)
}

// defaultActionCard is Proxifier's unchangeable "Default" rule, shown as a
// distinct strip above the list rather than as a row that looks editable.
func (a *App) defaultActionCard(prof *config.Profile) layout.Widget {
	t := a.th
	return t.card(16, func(gtx layout.Context) layout.Dimensions {
		if a.set.defaultAction.update(gtx) {
			prof.DefaultAction = config.AllActions[a.set.defaultAction.index]
			a.save()
		}
		// Keep the control in step with the profile that is actually active.
		for i, act := range config.AllActions {
			if act == prof.DefaultAction {
				a.set.defaultAction.set(i)
			}
		}
		if a.set.defaultProxy.Clicked(gtx) {
			a.openModal(newProxyPickModal(a, prof.DefaultProxyID, func(id string) {
				p := a.cfg.Active()
				if p != nil {
					p.DefaultProxyID = id
					a.save()
				}
			}))
		}

		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(t.eyebrow("When no rule matches").Layout),
					spacer(5),
					layout.Rigid(t.muted("The fallback for every connection the list above does not cover.").Layout),
				)
			}),
			hspacer(16),
			layout.Rigid(t.segment(a.set.defaultAction)),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if prof.DefaultAction != config.ActionProxy {
					return layout.Dimensions{}
				}
				name := "choose..."
				if p := a.cfg.FindProxy(prof.DefaultProxyID); p != nil {
					name = p.Label
					if name == "" {
						name = p.Address()
					}
				}
				return layout.Inset{Left: 10}.Layout(gtx,
					t.button(&a.set.defaultProxy, btnGhost, truncate(name, 22)))
			}),
		)
	})
}

func (a *App) ruleRow(prof *config.Profile, i int) layout.Widget {
	t := a.th
	r := prof.Rules[i]
	rc := &a.ruleRows[i]

	return func(gtx layout.Context) layout.Dimensions {
		bg := t.C.Surface
		if rc.row.Hovered() {
			bg = t.C.SurfaceAlt
		}
		return rc.row.Layout(gtx, background(bg, 11, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 14, Bottom: 14, Left: 16, Right: 12}.Layout(gtx,
				func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(t.checkDot(&rc.toggle, r.Enabled)),
						hspacer(14),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							l := t.text(12, t.C.TextDim, strconv.Itoa(i+1))
							return l.Layout(gtx)
						}),
						hspacer(12),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							name := r.Name
							if name == "" {
								name = "Unnamed rule"
							}
							nameCol := t.C.Text
							if !r.Enabled {
								nameCol = t.C.TextDim
							}
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(t.text(14, nameCol, name).Layout),
								spacer(5),
								layout.Rigid(t.muted(ruleSummary(r)).Layout),
							)
						}),
						hspacer(12),
						layout.Rigid(t.badge(a.actionLabel(r.Action, r.ProxyID), a.actionColor(r.Action))),
						hspacer(8),
						layout.Rigid(t.iconButton(&rc.up, iconUp, t.C.TextDim)),
						layout.Rigid(t.iconButton(&rc.down, iconDown, t.C.TextDim)),
						layout.Rigid(t.iconButton(&rc.edit, iconEdit, t.C.TextMuted)),
						layout.Rigid(t.iconButton(&rc.remove, iconDelete, t.C.Danger)),
					)
				})
		}))
	}
}

// ruleSummary condenses the three match criteria into one line. It is clipped
// rather than wrapped so every row keeps the same height.
func ruleSummary(r config.Rule) string {
	apps := summarise(r.Applications, "any application")
	if r.MatchChildren && len(r.Applications) > 0 {
		apps += " (+ children)"
	}
	parts := []string{apps, summarise(r.TargetHosts, "any host")}
	if strings.TrimSpace(r.Ports) == "" {
		parts = append(parts, "any port")
	} else {
		parts = append(parts, "ports "+r.Ports)
	}
	return truncate(strings.Join(parts, "  ·  "), 96)
}
