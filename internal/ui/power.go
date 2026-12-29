package ui

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"golang.org/x/exp/shiny/materialdesign/icons"
)

// powerButton is the large ring the whole dashboard is built around. Its
// colour is the primary indicator of engine state: amber when stopped, green
// when running.
type powerButton struct {
	click widget.Clickable
	icon  *widget.Icon
}

func newPowerButton() *powerButton {
	ic, _ := widget.NewIcon(icons.ActionPowerSettingsNew)
	return &powerButton{icon: ic}
}

// Clicked reports a press this frame.
func (p *powerButton) Clicked(gtx layout.Context) bool { return p.click.Clicked(gtx) }

// circle fills a disc centred on c with radius r.
func circle(gtx layout.Context, col color.NRGBA, c image.Point, r int) {
	rect := image.Rectangle{
		Min: image.Pt(c.X-r, c.Y-r),
		Max: image.Pt(c.X+r, c.Y+r),
	}
	paint.FillShape(gtx.Ops, col, clip.Ellipse(rect).Op(gtx.Ops))
}

// layout draws the button at the given diameter. running selects the accent,
// and busy dims it while the engine is starting or stopping.
func (t *Theme) power(p *powerButton, diameter unit.Dp, running, busy bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		d := gtx.Dp(diameter)
		size := image.Pt(d, d)
		gtx.Constraints = layout.Exact(size)

		return p.click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			accent := t.C.Amber
			if running {
				accent = t.C.Green
			}
			if busy {
				accent = t.C.TextDim
			} else if p.click.Hovered() {
				accent = lighten(accent, 26)
			}

			c := image.Pt(d/2, d/2)
			r := d / 2
			ring := gtx.Dp(7)
			gap := gtx.Dp(9)

			// A soft halo so the ring reads as lit rather than painted on.
			circle(gtx, alpha(accent, 0x22), c, r)
			circle(gtx, accent, c, r-gtx.Dp(4))
			circle(gtx, t.C.Bg, c, r-gtx.Dp(4)-ring)

			face := t.C.Surface
			if p.click.Pressed() {
				face = t.C.SurfaceAlt
			}
			circle(gtx, face, c, r-gtx.Dp(4)-ring-gap)

			// Power glyph, centred.
			gs := d / 3
			off := op.Offset(image.Pt(c.X-gs/2, c.Y-gs/2)).Push(gtx.Ops)
			icx := gtx
			icx.Constraints = layout.Exact(image.Pt(gs, gs))
			p.icon.Layout(icx, accent)
			off.Pop()

			return layout.Dimensions{Size: size}
		})
	}
}

// statusPill is the small rounded badge that spells out the engine state in
// words next to the button.
func (t *Theme) statusPill(running bool, label string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		col := t.C.Amber
		if running {
			col = t.C.Green
		}
		return background(alpha(col, 0x1F), 20, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 7, Bottom: 7, Left: 14, Right: 16}.Layout(gtx,
				func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							d := gtx.Dp(8)
							circle(gtx, col, image.Pt(d/2, d/2), d/2)
							return layout.Dimensions{Size: image.Pt(d, d)}
						}),
						hspacer(8),
						layout.Rigid(t.text(13, col, label).Layout),
					)
				})
		})(gtx)
	}
}
