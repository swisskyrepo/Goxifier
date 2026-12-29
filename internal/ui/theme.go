// Package ui is Goxifier's window: a dark, custom-drawn interface built on Gio.
//
// Nothing here uses native Windows controls, so the whole surface is styled
// consistently: rounded cards, pill toggles and a circular power button that
// carries the engine's state through its colour.
package ui

import (
	"image"
	"image/color"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// Colors is the palette. It is deliberately small: a background ramp of three
// greys, one text colour and its muted variant, and three status accents.
type Colors struct {
	Bg         color.NRGBA // window background
	Sidebar    color.NRGBA // navigation column
	Surface    color.NRGBA // cards
	SurfaceAlt color.NRGBA // rows inside cards, hover states
	Border     color.NRGBA // hairlines and outlines
	Text       color.NRGBA
	TextMuted  color.NRGBA
	TextDim    color.NRGBA
	Accent     color.NRGBA // primary action
	Green      color.NRGBA // running
	Amber      color.NRGBA // stopped
	Blue       color.NRGBA // values and links
	Danger     color.NRGBA
	Shade      color.NRGBA // modal scrim
}

func dark() Colors {
	return Colors{
		Bg:         rgb(0x171A21),
		Sidebar:    rgb(0x12151B),
		Surface:    rgb(0x212632),
		SurfaceAlt: rgb(0x2A303E),
		Border:     rgb(0x2F3644),
		Text:       rgb(0xE8EBF2),
		TextMuted:  rgb(0x9AA3B7),
		TextDim:    rgb(0x6B7488),
		Accent:     rgb(0x3DDC84),
		Green:      rgb(0x3DDC84),
		Amber:      rgb(0xF4B740),
		Blue:       rgb(0x5AA9FF),
		Danger:     rgb(0xF05252),
		Shade:      color.NRGBA{A: 0xB0},
	}
}

func rgb(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xFF}
}

// alpha returns c at the given opacity, for hover and disabled states.
func alpha(c color.NRGBA, a uint8) color.NRGBA {
	c.A = a
	return c
}

// Theme bundles the palette with the Gio text theme.
type Theme struct {
	*material.Theme
	C Colors
}

// NewTheme builds the dark theme.
func NewTheme() *Theme {
	base := material.NewTheme()
	base.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	c := dark()
	base.Palette = material.Palette{
		Bg:         c.Bg,
		Fg:         c.Text,
		ContrastBg: c.Accent,
		ContrastFg: rgb(0x0E1116),
	}
	base.TextSize = 14
	return &Theme{Theme: base, C: c}
}

// ---------------------------------------------------------------- drawing ---

// fillRR paints a rounded rectangle of the given size at the current origin.
func fillRR(gtx layout.Context, col color.NRGBA, size image.Point, r int) {
	rr := clip.RRect{Rect: image.Rectangle{Max: size}, NE: r, NW: r, SE: r, SW: r}
	paint.FillShape(gtx.Ops, col, rr.Op(gtx.Ops))
}

// background paints col behind w, with rounded corners of radius r dp.
func background(col color.NRGBA, r unit.Dp, w layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		rec := op.Record(gtx.Ops)
		dims := w(gtx)
		call := rec.Stop()
		fillRR(gtx, col, dims.Size, gtx.Dp(r))
		call.Add(gtx.Ops)
		return dims
	}
}

// hairline is a one-pixel divider that fills the available width.
func (t *Theme) hairline(gtx layout.Context) layout.Dimensions {
	h := gtx.Dp(1)
	size := image.Pt(gtx.Constraints.Max.X, h)
	paint.FillShape(gtx.Ops, t.C.Border, clip.Rect{Max: size}.Op())
	return layout.Dimensions{Size: size}
}

// spacer is vertical whitespace.
func spacer(v unit.Dp) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Height: v}.Layout)
}

// hspacer is horizontal whitespace.
func hspacer(v unit.Dp) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Width: v}.Layout)
}

// ------------------------------------------------------------------- text ---

func (t *Theme) text(size unit.Sp, col color.NRGBA, s string) material.LabelStyle {
	l := material.Label(t.Theme, size, s)
	l.Color = col
	return l
}

// body is the default paragraph style.
func (t *Theme) body(s string) material.LabelStyle { return t.text(14, t.C.Text, s) }

// muted is secondary explanatory text.
func (t *Theme) muted(s string) material.LabelStyle { return t.text(13, t.C.TextMuted, s) }

// eyebrow is the small upper-case label above a value, as used on the
// dashboard rows.
func (t *Theme) eyebrow(s string) material.LabelStyle {
	l := t.text(11, t.C.TextDim, upper(s))
	l.Font.Weight = font.Bold
	return l
}

// title is a page heading.
func (t *Theme) title(s string) material.LabelStyle {
	l := t.text(22, t.C.Text, s)
	l.Font.Weight = font.SemiBold
	return l
}

// strong is emphasised body text.
func (t *Theme) strong(s string) material.LabelStyle {
	l := t.text(14, t.C.Text, s)
	l.Font.Weight = font.SemiBold
	return l
}

func upper(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'a' && r <= 'z' {
			out[i] = r - 32
		}
	}
	return string(out)
}

// ---------------------------------------------------------------- widgets ---

// card wraps content in a rounded surface with padding.
func (t *Theme) card(pad unit.Dp, w layout.Widget) layout.Widget {
	return background(t.C.Surface, 12, func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(pad).Layout(gtx, w)
	})
}

// buttonKind selects a button's colour treatment.
type buttonKind int

const (
	btnPrimary buttonKind = iota
	btnGhost
	btnDanger
	// btnAmber carries the same tinted-amber treatment as the stopped-state
	// pill, for controls that name something rather than perform an action.
	btnAmber
)

// button draws a compact pill button.
func (t *Theme) button(click *widget.Clickable, kind buttonKind, label string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		bg, fg := t.buttonColors(kind, click.Hovered())
		return click.Layout(gtx, background(bg, 8, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 9, Bottom: 9, Left: 16, Right: 16}.Layout(gtx,
				func(gtx layout.Context) layout.Dimensions {
					l := t.text(13, fg, label)
					l.Font.Weight = font.Medium
					return l.Layout(gtx)
				})
		}))
	}
}

func lighten(c color.NRGBA, by uint8) color.NRGBA {
	add := func(v uint8) uint8 {
		if int(v)+int(by) > 255 {
			return 255
		}
		return v + by
	}
	return color.NRGBA{R: add(c.R), G: add(c.G), B: add(c.B), A: c.A}
}

// toggle is a pill switch. Gio's checkbox looks like a checkbox; this reads as
// a modern on/off control and carries the accent colour when enabled.
func (t *Theme) toggle(b *widget.Bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		b.Update(gtx)
		w, h := gtx.Dp(40), gtx.Dp(22)
		pad := gtx.Dp(3)
		knob := h - 2*pad

		track := t.C.SurfaceAlt
		if b.Value {
			track = t.C.Accent
		}
		return b.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Exact(image.Pt(w, h))
			fillRR(gtx, track, image.Pt(w, h), h/2)

			x := pad
			if b.Value {
				x = w - pad - knob
			}
			def := op.Offset(image.Pt(x, pad)).Push(gtx.Ops)
			kc := t.C.Text
			if b.Value {
				kc = rgb(0x0E1116)
			}
			fillRR(gtx, kc, image.Pt(knob, knob), knob/2)
			def.Pop()
			return layout.Dimensions{Size: image.Pt(w, h)}
		})
	}
}

// toggleRow is a labelled switch with optional explanatory text beneath.
func (t *Theme) toggleRow(b *widget.Bool, label, help string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 10, Bottom: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(t.body(label).Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							if help == "" {
								return layout.Dimensions{}
							}
							return layout.Inset{Top: 3, Right: 24}.Layout(gtx, t.muted(help).Layout)
						}),
					)
				}),
				layout.Rigid(t.toggle(b)),
			)
		})
	}
}

// segment is a horizontal group of mutually exclusive options, used instead of
// a dropdown so the choices stay visible.
type segment struct {
	options []string
	clicks  []widget.Clickable
	index   int
}

func newSegment(options []string, index int) *segment {
	return &segment{options: options, clicks: make([]widget.Clickable, len(options)), index: index}
}

func (s *segment) set(i int) {
	if i >= 0 && i < len(s.options) {
		s.index = i
	}
}

// update reports whether the selection changed this frame.
func (s *segment) update(gtx layout.Context) bool {
	changed := false
	for i := range s.clicks {
		if s.clicks[i].Clicked(gtx) {
			s.index = i
			changed = true
		}
	}
	return changed
}

func (t *Theme) segment(s *segment) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return background(t.C.SurfaceAlt, 9, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(3).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				children := make([]layout.FlexChild, 0, len(s.options))
				for i := range s.options {
					i := i
					children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						selected := i == s.index
						bg := color.NRGBA{}
						fg := t.C.TextMuted
						if selected {
							bg, fg = t.C.Accent, rgb(0x0E1116)
						} else if s.clicks[i].Hovered() {
							bg, fg = alpha(t.C.Text, 0x14), t.C.Text
						}
						return s.clicks[i].Layout(gtx, background(bg, 7, func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Top: 7, Bottom: 7, Left: 18, Right: 18}.Layout(gtx,
								func(gtx layout.Context) layout.Dimensions {
									l := t.text(13, fg, s.options[i])
									l.Font.Weight = font.Medium
									return l.Layout(gtx)
								})
						}))
					}))
				}
				return layout.Flex{}.Layout(gtx, children...)
			})
		})(gtx)
	}
}

// iconAction is a button that carries an icon instead of a word, with the word
// appearing beneath it on hover. The label is what makes an icon-only control
// discoverable, so the two are built together and never used apart.
//
// It takes the same colour treatments as button, so an icon in a page header
// still reads as the primary action of that page.
func (t *Theme) iconAction(c *widget.Clickable, ic *widget.Icon, kind buttonKind, tip string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		bg, fg := t.buttonColors(kind, c.Hovered())
		dims := c.Layout(gtx, background(bg, 8, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(9).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				sz := gtx.Dp(18)
				gtx.Constraints = layout.Exact(image.Pt(sz, sz))
				if ic == nil {
					return layout.Dimensions{Size: image.Pt(sz, sz)}
				}
				return ic.Layout(gtx, fg)
			})
		}))
		if c.Hovered() {
			_ = t.tooltip(gtx, dims.Size, tip)
		}
		return dims
	}
}

// buttonColors is the shared palette behind button and iconAction.
func (t *Theme) buttonColors(kind buttonKind, hovered bool) (bg, fg color.NRGBA) {
	switch kind {
	case btnPrimary:
		bg, fg = t.C.Accent, rgb(0x0E1116)
	case btnDanger:
		bg, fg = alpha(t.C.Danger, 0x22), t.C.Danger
	case btnAmber:
		bg, fg = alpha(t.C.Amber, 0x22), t.C.Amber
	default:
		bg, fg = t.C.SurfaceAlt, t.C.Text
	}
	if hovered {
		if kind == btnPrimary {
			bg = lighten(bg, 18)
		} else {
			bg = lighten(bg, 12)
		}
	}
	return bg, fg
}

// tooltip paints a label below a control of the given size, and reports the
// rectangle it used, relative to the control's own origin.
//
// It is deferred, so it draws over whatever follows it in the frame instead of
// being painted under the next row. It is also right-aligned to the control:
// every button that uses one sits at the right-hand edge of a header or a row,
// where a centred tooltip would run off the window.
func (t *Theme) tooltip(gtx layout.Context, over image.Point, label string) image.Rectangle {
	if label == "" {
		return image.Rectangle{}
	}
	body := background(t.C.SurfaceAlt, 6, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Point{}
		return layout.Inset{Top: 5, Bottom: 5, Left: 9, Right: 9}.Layout(gtx,
			t.text(12, t.C.Text, label).Layout)
	})

	// Measured first so the result can be placed by its own width. The
	// recording is discarded; only the size is kept.
	mgtx := gtx
	mgtx.Constraints = layout.Constraints{Max: image.Pt(1e6, 1e6)}
	rec := op.Record(mgtx.Ops)
	size := body(mgtx).Size
	rec.Stop()

	at := image.Pt(over.X-size.X, over.Y+gtx.Dp(6))
	macro := op.Record(gtx.Ops)
	off := op.Offset(at).Push(gtx.Ops)
	dgtx := gtx
	dgtx.Constraints = layout.Exact(size)
	body(dgtx)
	off.Pop()
	op.Defer(gtx.Ops, macro.Stop())
	return image.Rectangle{Min: at, Max: at.Add(size)}
}

// iconButton is a compact square button used in list rows.
func (t *Theme) iconButton(c *widget.Clickable, ic *widget.Icon, col color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		bg := color.NRGBA{}
		if c.Hovered() {
			bg = alpha(t.C.Text, 0x16)
		}
		return c.Layout(gtx, background(bg, 8, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(7).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				sz := gtx.Dp(18)
				gtx.Constraints = layout.Exact(image.Pt(sz, sz))
				if ic == nil {
					return layout.Dimensions{Size: image.Pt(sz, sz)}
				}
				return ic.Layout(gtx, col)
			})
		}))
	}
}

// badge is a small coloured chip that carries a rule's action.
func (t *Theme) badge(text string, col color.NRGBA) layout.Widget {
	return background(alpha(col, 0x24), 6, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 3, Bottom: 3, Left: 8, Right: 8}.Layout(gtx,
			func(gtx layout.Context) layout.Dimensions {
				l := t.text(11, col, text)
				l.Font.Weight = font.Medium
				return l.Layout(gtx)
			})
	})
}

// checkDot is the round enable/disable control at the head of a rule row.
func (t *Theme) checkDot(c *widget.Clickable, on bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			d := gtx.Dp(20)
			col := t.C.TextDim
			if on {
				col = t.C.Accent
			} else if c.Hovered() {
				col = t.C.TextMuted
			}
			circle(gtx, alpha(col, 0x2A), image.Pt(d/2, d/2), d/2)
			if on {
				circle(gtx, col, image.Pt(d/2, d/2), d/2-gtx.Dp(5))
			}
			return layout.Dimensions{Size: image.Pt(d, d)}
		})
	}
}

// field is a labelled single-line text input.
//
// The input box fills the width it is given. An editor left to its own devices
// sizes to the text inside it, which leaves a column of boxes of different
// widths wherever fields are stacked. The single Flexed child is what forces
// the fill: it takes the whole row regardless of how much text there is.
func (t *Theme) field(ed *widget.Editor, label, hint string) layout.Widget {
	return t.fieldWith(ed, label, hint, nil)
}

// fieldWith is field with something sharing the box, drawn after the text.
// Whatever it is has to be no taller than a line, or the field will stand
// taller than the ones beside it in the same row.
func (t *Theme) fieldWith(ed *widget.Editor, label, hint string, trailing layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(t.eyebrow(label).Layout),
			spacer(6),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return background(t.C.SurfaceAlt, 8, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return layout.Inset{Top: 10, Bottom: 10, Left: 12, Right: 12}.Layout(gtx,
						func(gtx layout.Context) layout.Dimensions {
							gtx.Constraints.Min.X = gtx.Constraints.Max.X
							e := material.Editor(t.Theme, ed, hint)
							e.Color = t.C.Text
							e.HintColor = t.C.TextDim
							e.TextSize = 14
							children := []layout.FlexChild{layout.Flexed(1, e.Layout)}
							if trailing != nil {
								children = append(children, hspacer(8), layout.Rigid(trailing))
							}
							return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
						})
				})(gtx)
			}),
		)
	}
}

// secretMask stands in for each character of a hidden secret.
const secretMask = '•'

// secretField is a field whose contents are hidden, with an eye in the box to
// show them: a password that cannot be read back is a password that gets typed
// wrong twice.
//
// The mask is the state, so there is nothing to keep in step with it. A dialog
// builds its editors when it opens, which means a password is never already
// showing when the dialog comes back.
func (t *Theme) secretField(ed *widget.Editor, show *widget.Clickable, label, hint string) layout.Widget {
	return t.fieldWith(ed, label, hint, func(gtx layout.Context) layout.Dimensions {
		if show.Clicked(gtx) {
			if ed.Mask == 0 {
				ed.Mask = secretMask
			} else {
				ed.Mask = 0
			}
		}
		ic, tip := iconEye, "Show the password"
		if ed.Mask == 0 {
			ic, tip = iconEyeOff, "Hide the password"
		}
		col := t.C.TextDim
		if show.Hovered() {
			col = t.C.Text
		}
		dims := show.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			// Padded sideways only, and measured in the same units as the text
			// rather than in pixels: the height of the box is the height of a
			// line of it, and an icon taller than that would push the field
			// out of line with the ones next to it.
			return layout.Inset{Left: 3, Right: 3}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				sz := gtx.Sp(15)
				gtx.Constraints = layout.Exact(image.Pt(sz, sz))
				if ic == nil {
					return layout.Dimensions{Size: image.Pt(sz, sz)}
				}
				return ic.Layout(gtx, col)
			})
		})
		if show.Hovered() {
			_ = t.tooltip(gtx, dims.Size, tip)
		}
		return dims
	})
}
