package ui

import (
	"image"
	"strconv"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"goxifier/internal/config"
)

// profileModal is the profile manager: it switches the active profile and
// creates, renames and deletes them. It runs as one dialog with three states so
// that renaming and deleting never need a second modal stacked on top.
type profileModal struct {
	mode profileMode

	rows  []profileRow
	list  widget.List
	add   widget.Clickable
	close widget.Clickable

	// Shared by the naming and confirmation states.
	target       int // index being renamed or removed; -1 when adding
	nameEd       widget.Editor
	accept       widget.Clickable
	back         widget.Clickable
	problem      string
	focusPending bool
}

type profileMode int

const (
	profileList profileMode = iota
	profileNaming
	profileConfirming
)

type profileRow struct {
	pick   widget.Clickable
	rename widget.Clickable
	remove widget.Clickable
}

func newProfileModal(*App) *profileModal {
	m := &profileModal{target: -1}
	m.list.Axis = layout.Vertical
	m.nameEd.SingleLine = true
	m.nameEd.Submit = true
	return m
}

func (m *profileModal) layout(gtx layout.Context, a *App) layout.Dimensions {
	switch m.mode {
	case profileNaming:
		return m.layoutNaming(gtx, a)
	case profileConfirming:
		return m.layoutConfirm(gtx, a)
	default:
		return m.layoutList(gtx, a)
	}
}

// ------------------------------------------------------------------- list ---

func (m *profileModal) layoutList(gtx layout.Context, a *App) layout.Dimensions {
	t := a.th
	profiles := a.cfg.Profiles
	for len(m.rows) < len(profiles) {
		m.rows = append(m.rows, profileRow{})
	}

	if m.close.Clicked(gtx) {
		a.closeModal()
		return layout.Dimensions{}
	}
	if m.add.Clicked(gtx) {
		m.startNaming(-1, "")
	}
	for i := range profiles {
		if i >= len(m.rows) {
			break
		}
		// The row-wide clickable overlaps the rename and delete buttons, so
		// those presses reach it too. Read it first to drain the event, then
		// only treat it as "select this profile" if no button claimed it.
		rowClicked := m.rows[i].pick.Clicked(gtx)
		handled := false

		if m.rows[i].rename.Clicked(gtx) {
			handled = true
			m.startNaming(i, profiles[i].Name)
		}
		if m.rows[i].remove.Clicked(gtx) {
			handled = true
			m.target = i
			m.problem = ""
			m.mode = profileConfirming
			if len(profiles) <= 1 {
				m.problem = "At least one profile must remain."
				m.mode = profileList
			}
		}
		if !handled && rowClicked {
			a.activateProfile(profiles[i].Name)
			a.closeModal()
			return layout.Dimensions{}
		}
	}

	body := func(gtx layout.Context) layout.Dimensions {
		l := material.List(t.Theme, &m.list)
		l.AnchorStrategy = material.Overlay
		return l.Layout(gtx, len(profiles), func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Inset{Bottom: 8, Right: 8}.Layout(gtx, m.row(a, i))
		})
	}

	return a.dialog(gtx, "Profiles",
		"Only one profile is enforced at a time. Switching applies to connections opened from now on.",
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Flexed(1, body),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if m.problem == "" {
						return layout.Dimensions{}
					}
					return layout.Inset{Top: 10}.Layout(gtx, t.text(13, t.C.Danger, m.problem).Layout)
				}),
			)
		},
		t.button(&m.add, btnGhost, "New profile"),
		t.button(&m.close, btnPrimary, "Close"),
	)
}

func (m *profileModal) row(a *App, i int) layout.Widget {
	t := a.th
	p := a.cfg.Profiles[i]
	row := &m.rows[i]

	return func(gtx layout.Context) layout.Dimensions {
		active := p.Name == a.cfg.ActiveProfile
		bg := t.C.SurfaceAlt
		switch {
		case active:
			bg = alpha(t.C.Accent, 0x22)
		case row.pick.Hovered():
			bg = lighten(t.C.SurfaceAlt, 10)
		}
		enabled := 0
		for _, r := range p.Rules {
			if r.Enabled {
				enabled++
			}
		}
		detail := strconv.Itoa(enabled) + " active rules · otherwise " + p.DefaultAction.String()

		return row.pick.Layout(gtx, background(bg, 10, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Bottom: 12, Left: 14, Right: 8}.Layout(gtx,
				func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(t.strong(truncate(p.Name, 34)).Layout),
								spacer(4),
								layout.Rigid(t.muted(detail).Layout),
							)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							if !active {
								return layout.Dimensions{}
							}
							sz := gtx.Dp(18)
							gtx.Constraints = layout.Exact(image.Pt(sz, sz))
							return iconCheck.Layout(gtx, t.C.Accent)
						}),
						hspacer(6),
						layout.Rigid(t.iconButton(&row.rename, iconEdit, t.C.TextMuted)),
						layout.Rigid(t.iconButton(&row.remove, iconDelete, t.C.Danger)),
					)
				})
		}))
	}
}

// ----------------------------------------------------------- name a profile ---

func (m *profileModal) startNaming(index int, current string) {
	m.mode = profileNaming
	m.target = index
	m.problem = ""
	m.nameEd.SetText(current)
	m.focusPending = true
}

func (m *profileModal) layoutNaming(gtx layout.Context, a *App) layout.Dimensions {
	t := a.th
	if m.focusPending {
		gtx.Execute(key.FocusCmd{Tag: &m.nameEd})
		m.focusPending = false
	}

	// Enter accepts, so a name can be typed and confirmed without the mouse.
	submitted := false
	for {
		ev, ok := m.nameEd.Update(gtx)
		if !ok {
			break
		}
		if _, isSubmit := ev.(widget.SubmitEvent); isSubmit {
			submitted = true
		}
	}

	if m.back.Clicked(gtx) {
		m.mode = profileList
		m.problem = ""
		return layout.Dimensions{}
	}
	if m.accept.Clicked(gtx) || submitted {
		adding := m.target < 0
		before := a.cfg.ActiveProfile
		if err := m.apply(a); err != nil {
			m.problem = err.Error()
		} else {
			a.save()
			switch {
			case adding:
				// The new profile is now the active one, which is a change of
				// profile like any other.
				a.enforceProfileChange()
			case a.cfg.ActiveProfile != before:
				// The active profile was renamed. Nothing about the routing
				// changed, so there is nothing to restart, but the dashboard
				// is showing the old name beside the addresses.
				a.checkAddresses()
			}
			m.mode = profileList
			m.problem = ""
		}
		return layout.Dimensions{}
	}

	title, hint := "New profile", "For example: Work, Torrents, Gaming"
	if m.target >= 0 {
		title, hint = "Rename profile", "A new name for this profile"
	}

	return a.dialog(gtx, title, "",
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(t.field(&m.nameEd, "Profile name", hint)),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if m.problem == "" {
						return layout.Dimensions{}
					}
					return layout.Inset{Top: 12}.Layout(gtx, t.text(13, t.C.Danger, m.problem).Layout)
				}),
			)
		},
		t.button(&m.back, btnGhost, "Back"),
		t.button(&m.accept, btnPrimary, "Save"),
	)
}

// apply commits the naming form. The rules themselves live in config, so the
// interface never has to reason about duplicate names or the active selection.
func (m *profileModal) apply(a *App) error {
	name := m.nameEd.Text()
	if m.target < 0 {
		p, err := a.cfg.AddProfile(name)
		if err != nil {
			return err
		}
		// A profile nobody selects is not much use; make it the active one.
		a.cfg.ActiveProfile = p.Name
		return nil
	}
	if m.target >= len(a.cfg.Profiles) {
		return nil
	}
	return a.cfg.RenameProfile(a.cfg.Profiles[m.target].Name, name)
}

// ------------------------------------------------------------- confirm ---

func (m *profileModal) layoutConfirm(gtx layout.Context, a *App) layout.Dimensions {
	t := a.th
	if m.target < 0 || m.target >= len(a.cfg.Profiles) {
		m.mode = profileList
		return layout.Dimensions{}
	}
	name := a.cfg.Profiles[m.target].Name

	if m.back.Clicked(gtx) {
		m.mode = profileList
		return layout.Dimensions{}
	}
	if m.accept.Clicked(gtx) {
		before := a.cfg.ActiveProfile
		if err := a.cfg.RemoveProfile(name); err != nil {
			m.problem = err.Error()
		} else {
			a.save()
			m.rows = nil
			// Deleting the active profile hands over to another one, which may
			// route through a different proxy.
			if a.cfg.ActiveProfile != before {
				a.checkAddresses()
			}
		}
		m.mode = profileList
		return layout.Dimensions{}
	}

	return a.dialog(gtx, "Delete profile", "",
		func(gtx layout.Context) layout.Dimensions {
			return t.body("Delete \"" + name + "\" and all of its rules? This cannot be undone.").Layout(gtx)
		},
		t.button(&m.back, btnGhost, "Cancel"),
		t.button(&m.accept, btnDanger, "Delete"),
	)
}

var _ = config.ActionDirect
