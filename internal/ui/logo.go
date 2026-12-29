package ui

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
)

// The logo geometry, in fractions of the mark's side. A single path arrives
// from the left and splits at the turn: the bright branch is diverted upwards,
// the dim branch carries straight on.
//
// This is the sidebar copy of the mark. The taskbar and title bar use
// assets/icon.ico, which is a committed asset rather than a build output, so
// changing the numbers below moves the sidebar mark only — the icon file has to
// be redrawn separately to match.
const (
	logoRadius    = 0.225
	logoStroke    = 0.128
	logoTailX     = 0.200
	logoCornerX   = 0.545
	logoStraightX = 0.800
	logoBaseY     = 0.700
	logoHeadY     = 0.440
	logoTipY      = 0.215
	logoHeadW     = 0.128
	logoDirectA   = 0x55
)

var (
	logoTop    = color.NRGBA{R: 0x46, G: 0xE2, B: 0x8C, A: 0xFF}
	logoBottom = color.NRGBA{R: 0x1F, G: 0xA9, B: 0x63, A: 0xFF}
	logoGlyph  = color.NRGBA{R: 0x0D, G: 0x12, B: 0x18, A: 0xFF}
)

// logo draws the application mark at the given side length.
func (t *Theme) logo(side unit.Dp) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		s := gtx.Dp(side)
		f := float32(s)
		size := image.Pt(s, s)

		// Badge, with the same vertical gradient as the icon file.
		rad := int(logoRadius*f + 0.5)
		badge := clip.RRect{
			Rect: image.Rectangle{Max: size},
			NE:   rad, NW: rad, SE: rad, SW: rad,
		}
		defer badge.Push(gtx.Ops).Pop()
		paint.LinearGradientOp{
			Stop1:  f32.Pt(0, 0),
			Stop2:  f32.Pt(0, f),
			Color1: logoTop,
			Color2: logoBottom,
		}.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)

		w := logoStroke * f
		half := w / 2
		bar := func(x0, y0, x1, y1 float32, col color.NRGBA) {
			r := int(half + 0.5)
			rr := clip.RRect{
				Rect: image.Rect(int(x0), int(y0), int(x1), int(y1)),
				NE:   r, NW: r, SE: r, SW: r,
			}
			paint.FillShape(gtx.Ops, col, rr.Op(gtx.Ops))
		}

		// The branch that is not diverted, drawn first so the bright one wins
		// where they meet at the split.
		dim := logoGlyph
		dim.A = logoDirectA
		bar(logoCornerX*f, logoBaseY*f-half, logoStraightX*f+half, logoBaseY*f+half, dim)

		// Horizontal run into the split, then the diverted run upwards.
		bar(logoTailX*f-half, logoBaseY*f-half, logoCornerX*f+half, logoBaseY*f+half, logoGlyph)
		bar(logoCornerX*f-half, logoHeadY*f, logoCornerX*f+half, logoBaseY*f+half, logoGlyph)

		// Arrowhead.
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(f32.Pt(logoCornerX*f, logoTipY*f))
		p.LineTo(f32.Pt((logoCornerX-logoHeadW)*f, logoHeadY*f))
		p.LineTo(f32.Pt((logoCornerX+logoHeadW)*f, logoHeadY*f))
		p.Close()
		paint.FillShape(gtx.Ops, logoGlyph, clip.Outline{Path: p.End()}.Op())

		return layout.Dimensions{Size: size}
	}
}

// stateDot is the small coloured indicator that reports engine state where the
// logo used to double as one.
func (t *Theme) stateDot(running bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		col := t.C.Amber
		if running {
			col = t.C.Green
		}
		d := gtx.Dp(9)
		circle(gtx, col, image.Pt(d/2, d/2), d/2)
		return layout.Dimensions{Size: image.Pt(d, d)}
	}
}

var _ = op.Offset
