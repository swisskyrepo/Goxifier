package ui

import (
	"image"
	"image/color"
	"strconv"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
)

// arrowCol is the fixed width of the arrow between the two address columns,
// reserved in both the value row and the caption row so they align.
const arrowCol = unit.Dp(28)

// addressGap separates a flag from the address it belongs to.
const addressGap = unit.Dp(8)

// animFrame is how often the map's dashes are stepped. Thirty a second is
// smooth for something moving this slowly and costs a third of what redrawing
// with the display would.
const animFrame = 33 * time.Millisecond

func (a *App) dashboardPage(gtx layout.Context) layout.Dimensions {
	if a.power.Clicked(gtx) {
		a.toggleEngine()
	}
	if a.profileClick.Clicked(gtx) {
		a.openModal(newProfileModal(a))
	}
	if a.ipClick.Clicked(gtx) {
		a.checkAddresses()
	}

	running := a.eng.Running()
	a.mu.Lock()
	busy := a.busy
	a.mu.Unlock()

	subtitle := "Applications matched by the active profile are routed through the proxy."
	if running {
		subtitle = "Intercepting connections and applying " + a.cfg.ActiveProfile + "."
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(a.header("Dashboard", subtitle)),
		spacer(22),
		layout.Rigid(a.powerCard(running, busy)),
		spacer(16),
		// The address card carries two addresses, two flags and an arrow, so it
		// takes the larger share of the row.
		layout.Rigid(equalHeightRow(16, 1, 1.6, a.profileCard(), a.addressCard())),
		spacer(16),
		layout.Rigid(a.statsStrip()),
	)
}

// equalHeightRow places two widgets side by side at the same height, splitting
// the width between them by weight.
//
// Gio's Flex gives every child its natural height, which leaves the dashboard
// pair ragged: the address card grows by a line whenever a check reports a
// warning, and the profile card beside it would stay short. Both are measured
// first and then drawn again at the taller one's height. The measuring pass
// records into a macro that is thrown away, so none of its drawing or input
// areas reach the frame.
func equalHeightRow(gap unit.Dp, leftWeight, rightWeight float32, left, right layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		g := gtx.Dp(gap)
		avail := gtx.Constraints.Max.X - g
		if avail < 0 {
			avail = 0
		}
		leftW := int(float32(avail) * leftWeight / (leftWeight + rightWeight))
		rightW := avail - leftW

		measure := func(w layout.Widget, width int) int {
			mgtx := gtx
			mgtx.Constraints.Min = image.Pt(width, 0)
			mgtx.Constraints.Max.X = width
			rec := op.Record(mgtx.Ops)
			dims := w(mgtx)
			rec.Stop()
			return dims.Size.Y
		}
		h := measure(left, leftW)
		if rh := measure(right, rightW); rh > h {
			h = rh
		}

		draw := func(w layout.Widget, width int) {
			cgtx := gtx
			cgtx.Constraints = layout.Exact(image.Pt(width, h))
			w(cgtx)
		}
		draw(left, leftW)
		off := op.Offset(image.Pt(leftW+g, 0)).Push(gtx.Ops)
		draw(right, rightW)
		off.Pop()

		return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h)}
	}
}

// powerCard is the hero: the ring, the state in words, and one line of advice,
// over a map of the world with the exit country lit up.
//
// The card is assembled by hand rather than through t.card so that the map can
// run to the card's edges, underneath the padding the content sits in.
func (a *App) powerCard(running, busy bool) layout.Widget {
	t := a.th
	return func(gtx layout.Context) layout.Dimensions {
		rec := op.Record(gtx.Ops)
		dims := layout.UniformInset(28).Layout(gtx, a.powerCardContent(running, busy))
		content := rec.Stop()

		r := gtx.Dp(12)
		fillRR(gtx, t.C.Surface, dims.Size, r)

		if dims.Size.Y >= gtx.Dp(worldMinHeight) {
			card := clip.RRect{
				Rect: image.Rectangle{Max: dims.Size},
				NE:   r, NW: r, SE: r, SW: r,
			}.Push(gtx.Ops)
			moving := a.drawWorld(gtx, dims.Size, a.mapRoute(running))
			card.Pop()

			// The dashes are the only thing on the page that moves, and they
			// only move while traffic is being carried. Asking for the next
			// frame at a fixed interval keeps that from turning into a redraw
			// at whatever rate the display happens to run at.
			if moving {
				gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(animFrame)})
			}
		}

		content.Add(gtx.Ops)
		return dims
	}
}

func (a *App) powerCardContent(running, busy bool) layout.Widget {
	t := a.th
	return func(gtx layout.Context) layout.Dimensions {
		state := "Stopped"
		hint := "Click to start routing matched applications through the proxy."
		switch {
		case busy && running:
			state, hint = "Stopping", "Releasing the packet filter..."
		case busy:
			state, hint = "Starting", "Loading the packet filter..."
		case running:
			state = "Running"
			hint = "Matched applications are being tunnelled. Click to stop."
		}
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(layout.Spacer{Height: 6}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, t.power(a.power, unit.Dp(168), running, busy))
			}),
			spacer(20),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, t.statusPill(running, state))
			}),
			spacer(12),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, t.muted(hint).Layout)
			}),
			layout.Rigid(layout.Spacer{Height: 6}.Layout),
		)
	}
}

// profileCard mirrors PIA's server row: a label, the current selection in the
// accent colour, and a chevron that opens the picker.
func (a *App) profileCard() layout.Widget {
	t := a.th
	return func(gtx layout.Context) layout.Dimensions {
		p := a.cfg.Active()
		name := "(none)"
		detail := ""
		if p != nil {
			name = p.Name
			enabled := 0
			for _, r := range p.Rules {
				if r.Enabled {
					enabled++
				}
			}
			detail = strconv.Itoa(enabled) + " active rules · otherwise " + p.DefaultAction.String()
		}
		bg := t.C.Surface
		if a.profileClick.Hovered() {
			bg = t.C.SurfaceAlt
		}
		return a.profileClick.Layout(gtx, background(bg, 12, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(20).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(t.eyebrow("Active profile").Layout),
							spacer(8),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								l := t.text(19, t.C.Blue, truncate(name, 30))
								l.Font.Weight = font.SemiBold
								return l.Layout(gtx)
							}),
							spacer(6),
							layout.Rigid(t.muted(detail).Layout),
						)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						sz := gtx.Dp(22)
						gtx.Constraints = layout.Exact(image.Pt(sz, sz))
						return iconChevron.Layout(gtx, t.C.TextDim)
					}),
				)
			})
		}))
	}
}

// addressCard is the direct-versus-proxy comparison. Seeing two different
// addresses is the clearest possible confirmation that the tunnel works.
func (a *App) addressCard() layout.Widget {
	t := a.th
	return t.card(20, func(gtx layout.Context) layout.Dimensions {
		a.mu.Lock()
		direct, via, status := a.directIP, a.proxyIP, a.ipStatus
		directCC, proxyCC := a.directCC, a.proxyCC
		noProxy := a.noProxy
		a.mu.Unlock()

		blank := func(s string) string {
			if s == "" {
				return "—"
			}
			return s
		}
		// The flag goes ahead of the address, and its space is held even when
		// the country is unknown so the addresses do not shift as a check
		// lands.
		address := func(ip, cc string, col color.NRGBA) layout.Widget {
			return func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(t.flagBox(cc)),
					layout.Rigid(layout.Spacer{Width: addressGap}.Layout),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						l := t.text(addressSize(ip), col, blank(ip))
						l.Font.Weight = font.SemiBold
						return l.Layout(gtx)
					}),
				)
			}
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, t.eyebrow("Your address").Layout),
					layout.Rigid(t.iconAction(&a.ipClick, iconRefresh, btnGhost, "Check address")),
				)
			}),
			spacer(12),
			// The value row and the caption row share the same three-part
			// structure so the two columns line up under their labels.
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, address(direct, directCC, t.C.Text)),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(arrowCol), gtx.Dp(20)))
						return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							sz := gtx.Dp(18)
							gtx.Constraints = layout.Exact(image.Pt(sz, sz))
							return iconArrow.Layout(gtx, t.C.TextDim)
						})
					}),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						// Green is the colour of a tunnel that is carrying
						// traffic. A profile with no proxy shows the machine's
						// own address here, which has not been through
						// anything, so it stays in the plain colour and the
						// line underneath says why.
						col := t.C.TextDim
						if via != "" && !noProxy {
							col = t.C.Green
						}
						return address(via, proxyCC, col)(gtx)
					}),
				)
			}),
			spacer(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, t.eyebrow("Direct").Layout),
					layout.Rigid(layout.Spacer{Width: arrowCol}.Layout),
					layout.Flexed(1, t.eyebrow("Through the proxy").Layout),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if status == "" {
					return layout.Dimensions{}
				}
				return layout.Inset{Top: 10}.Layout(gtx, t.text(12, t.C.Amber, status).Layout)
			}),
		)
	})
}

// addressSize is the type size an address is set in. The card is sized so that
// the longest IPv4 address stays on one line beside its flag even in the
// smallest window; an IPv6 address is more than twice as long, so it steps down
// rather than pushing the card out of shape.
func addressSize(ip string) unit.Sp {
	if len(ip) > len("255.255.255.255") {
		return 13
	}
	return 18
}

// statsStrip is the counter row along the bottom of the dashboard.
func (a *App) statsStrip() layout.Widget {
	t := a.th
	return t.card(18, func(gtx layout.Context) layout.Dimensions {
		s := a.eng.Stats()
		type stat struct {
			label string
			value string
		}
		stats := []stat{
			{"Active", strconv.FormatInt(s.Active.Load(), 10)},
			{"Proxied", strconv.FormatInt(s.Established.Load(), 10)},
			{"Direct", strconv.FormatInt(s.Direct.Load(), 10)},
			{"Blocked", strconv.FormatInt(s.Blocked.Load(), 10)},
			{"Failed", strconv.FormatInt(s.Failed.Load(), 10)},
			{"DNS", strconv.FormatInt(s.DNSQueries.Load(), 10)},
		}
		children := make([]layout.FlexChild, 0, len(stats))
		for _, st := range stats {
			st := st
			children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						l := t.text(20, t.C.Text, st.value)
						l.Font.Weight = font.SemiBold
						return l.Layout(gtx)
					}),
					spacer(4),
					layout.Rigid(t.eyebrow(st.label).Layout),
				)
			}))
		}
		return layout.Flex{}.Layout(gtx, children...)
	})
}
