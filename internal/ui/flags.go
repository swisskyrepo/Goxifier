package ui

import (
	"image"
	"image/color"
	"math"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
)

// Flags are drawn rather than written. The interface uses the Go fonts, which
// carry no emoji, and Windows does not render the regional indicator pairs as
// flags in any case: the pair for France comes out as the letters "FR".
//
// Only flags that read correctly at the size they are shown at are drawn. A
// country that is not in the table falls back to its code in a chip, which
// says the same thing without pretending to be a flag it cannot draw. There is
// no attempt at heraldic accuracy: a coat of arms is a smudge at this size, so
// the flags that carry one are drawn without it.

// flagSize is the box a flag is drawn in, close to the usual 3:2 proportion
// and small enough to sit beside an address without crowding it.
var flagSize = image.Pt(20, 14)

// The colours the table is built from. Shared so that flags which really do
// share a colour look identical, and so a correction lands everywhere.
var (
	fRed       = color.NRGBA{R: 0xCE, G: 0x1B, B: 0x26, A: 0xFF}
	fDeepRed   = color.NRGBA{R: 0x9E, G: 0x1B, B: 0x32, A: 0xFF}
	fWhite     = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	fBlack     = color.NRGBA{R: 0x14, G: 0x14, B: 0x14, A: 0xFF}
	fBlue      = color.NRGBA{R: 0x1B, G: 0x4C, B: 0xA1, A: 0xFF}
	fNavy      = color.NRGBA{R: 0x0F, G: 0x2A, B: 0x63, A: 0xFF}
	fSkyBlue   = color.NRGBA{R: 0x74, G: 0xAC, B: 0xDF, A: 0xFF}
	fCyan      = color.NRGBA{R: 0x5B, G: 0xC2, B: 0xE7, A: 0xFF}
	fGreen     = color.NRGBA{R: 0x0F, G: 0x8A, B: 0x40, A: 0xFF}
	fDeepGreen = color.NRGBA{R: 0x0A, G: 0x5F, B: 0x2E, A: 0xFF}
	fYellow    = color.NRGBA{R: 0xFC, G: 0xD1, B: 0x16, A: 0xFF}
	fGold      = color.NRGBA{R: 0xFF, G: 0xCE, B: 0x00, A: 0xFF}
	fOrange    = color.NRGBA{R: 0xF1, G: 0x87, B: 0x2C, A: 0xFF}
	fSaffron   = color.NRGBA{R: 0xF1, G: 0x93, B: 0x3B, A: 0xFF}
)

// band is one stripe of a flag. A weight of zero counts as one, so an equal
// tricolour needs no weights at all.
type band struct {
	col    color.NRGBA
	weight float32
}

// motifKind is the extra device drawn over the stripes.
type motifKind int

const (
	motifDisc motifKind = iota
	motifStar
	motifHexagram
	motifNordic   // off-centre cross, as on the Scandinavian flags
	motifCross    // centred cross with arms short of the edges
	motifUnion    // the Union flag, over the whole box or over a canton
	motifCanton   // a plain rectangle in the upper hoist
	motifTriangle // a triangle rising from the hoist
	motifDiamond
	motifCrescent
	motifLeaf
)

// motif is one device. x and y are the centre as a fraction of the width and
// height; size is a radius or half-extent as a fraction of the height. Which
// of the fields matter depends on the kind.
type motif struct {
	kind motifKind
	col  color.NRGBA
	col2 color.NRGBA
	x, y float32
	size float32
}

// flagSpec is a flag as a list of stripes plus the devices drawn over them.
type flagSpec struct {
	bands  []band
	vert   bool
	motifs []motif
}

func hor(cols ...color.NRGBA) flagSpec  { return flagSpec{bands: equal(cols)} }
func vert(cols ...color.NRGBA) flagSpec { return flagSpec{bands: equal(cols), vert: true} }

func equal(cols []color.NRGBA) []band {
	out := make([]band, len(cols))
	for i, c := range cols {
		out[i] = band{col: c}
	}
	return out
}

// weighted builds stripes of unequal width, as on the flags where the middle
// band is the wide one.
func weighted(vertical bool, pairs ...any) flagSpec {
	f := flagSpec{vert: vertical}
	for i := 0; i+1 < len(pairs); i += 2 {
		col, _ := pairs[i].(color.NRGBA)
		w, _ := pairs[i+1].(float64)
		f.bands = append(f.bands, band{col: col, weight: float32(w)})
	}
	return f
}

func (f flagSpec) with(m ...motif) flagSpec {
	f.motifs = append(f.motifs, m...)
	return f
}

// disc, star and the rest are shorthands for the table below.
func disc(c color.NRGBA, x, y, size float32) motif {
	return motif{kind: motifDisc, col: c, x: x, y: y, size: size}
}

func star(c color.NRGBA, x, y, size float32) motif {
	return motif{kind: motifStar, col: c, x: x, y: y, size: size}
}

// nordic is the cross set towards the hoist. The second colour, when given, is
// an inner cross drawn over the first.
func nordic(c, inner color.NRGBA) motif {
	return motif{kind: motifNordic, col: c, col2: inner}
}

func union() motif { return motif{kind: motifUnion, x: 0.5, y: 0.5, size: 1} }

// unionCanton is the Union flag reduced to the upper hoist quarter.
func unionCanton() motif { return motif{kind: motifUnion, x: 0.25, y: 0.25, size: 0.5} }

// flags is the table. Entries are keyed by ISO 3166-1 alpha-2 code.
var flags = map[string]flagSpec{
	// Vertical tricolours.
	"FR": vert(fBlue, fWhite, fRed),
	"IT": vert(fGreen, fWhite, fRed),
	"IE": vert(fGreen, fWhite, fOrange),
	"BE": vert(fBlack, fYellow, fRed),
	"RO": vert(fBlue, fYellow, fRed),
	"MX": vert(fDeepGreen, fWhite, fDeepRed),
	"NG": vert(fGreen, fWhite, fGreen),
	"PE": vert(fRed, fWhite, fRed),

	// Horizontal stripes.
	"NL": hor(fRed, fWhite, fBlue),
	"RU": hor(fWhite, fBlue, fRed),
	"DE": hor(fBlack, fRed, fGold),
	"AT": hor(fRed, fWhite, fRed),
	"LT": hor(fYellow, fGreen, fRed),
	"EE": hor(fBlue, fBlack, fWhite),
	"LU": hor(fRed, fWhite, fCyan),
	"HU": hor(fRed, fWhite, fGreen),
	"BG": hor(fWhite, fGreen, fRed),
	"UA": hor(fBlue, fYellow),
	"PL": hor(fWhite, fRed),
	"ID": hor(fRed, fWhite),
	"MC": hor(fRed, fWhite),
	"LV": weighted(false, fDeepRed, 2.0, fWhite, 1.0, fDeepRed, 2.0),
	"ES": weighted(false, fRed, 1.0, fYellow, 2.0, fRed, 1.0),
	"CO": weighted(false, fYellow, 2.0, fBlue, 1.0, fRed, 1.0),
	"TH": weighted(false, fRed, 1.0, fWhite, 1.0, fNavy, 2.0, fWhite, 1.0, fRed, 1.0),

	// Stripes with a device.
	"IN": hor(fSaffron, fWhite, fGreen).with(disc(fNavy, 0.5, 0.5, 0.16)),
	"AR": hor(fSkyBlue, fWhite, fSkyBlue).with(disc(fGold, 0.5, 0.5, 0.13)),
	"PT": weighted(true, fGreen, 2.0, fRed, 3.0).with(disc(fGold, 0.4, 0.5, 0.2)),
	"JP": hor(fWhite).with(disc(fRed, 0.5, 0.5, 0.3)),
	"BD": hor(fDeepGreen).with(disc(fRed, 0.45, 0.5, 0.28)),
	"BR": hor(fGreen).with(
		motif{kind: motifDiamond, col: fGold, x: 0.5, y: 0.5, size: 0.84},
		disc(fNavy, 0.5, 0.5, 0.24)),
	"VN": hor(fRed).with(star(fGold, 0.5, 0.5, 0.32)),
	"CN": hor(fRed).with(
		star(fGold, 0.22, 0.28, 0.17),
		disc(fGold, 0.40, 0.14, 0.05),
		disc(fGold, 0.47, 0.25, 0.05),
		disc(fGold, 0.47, 0.40, 0.05),
		disc(fGold, 0.40, 0.51, 0.05)),
	"TR": hor(fRed).with(
		motif{kind: motifCrescent, col: fWhite, col2: fRed, x: 0.38, y: 0.5, size: 0.3},
		star(fWhite, 0.62, 0.5, 0.16)),
	"SG": hor(fRed, fWhite).with(
		motif{kind: motifCrescent, col: fWhite, col2: fRed, x: 0.2, y: 0.25, size: 0.17}),
	"IL": weighted(false, fWhite, 1.0, fBlue, 0.6, fWhite, 2.0, fBlue, 0.6, fWhite, 1.0).
		with(motif{kind: motifHexagram, col: fBlue, x: 0.5, y: 0.5, size: 0.22}),
	"CZ": hor(fWhite, fRed).with(
		motif{kind: motifTriangle, col: fBlue, size: 0.45}),
	"CA": weighted(true, fRed, 1.0, fWhite, 2.0, fRed, 1.0).
		with(motif{kind: motifLeaf, col: fRed, x: 0.5, y: 0.5, size: 0.34}),

	// Crosses.
	"DK": hor(fRed).with(nordic(fWhite, color.NRGBA{})),
	"SE": hor(fBlue).with(nordic(fGold, color.NRGBA{})),
	"FI": hor(fWhite).with(nordic(fBlue, color.NRGBA{})),
	"NO": hor(fRed).with(nordic(fWhite, fNavy)),
	"IS": hor(fNavy).with(nordic(fWhite, fRed)),
	"CH": hor(fRed).with(motif{kind: motifCross, col: fWhite}),
	"GR": weighted(false,
		fBlue, 1.0, fWhite, 1.0, fBlue, 1.0, fWhite, 1.0, fBlue, 1.0,
		fWhite, 1.0, fBlue, 1.0, fWhite, 1.0, fBlue, 1.0).
		// The canton is square, which is a smaller fraction of the width than
		// of the height on a flag two thirds as tall as it is wide.
		with(
			motif{kind: motifCanton, col: fBlue, x: 0.37, y: 5.0 / 9},
			motif{kind: motifCross, col: fWhite, x: 0.37, y: 5.0 / 9}),

	// The Union flag and the flags that carry it.
	"GB": hor(fNavy).with(union()),
	"AU": hor(fNavy).with(unionCanton(),
		star(fWhite, 0.25, 0.78, 0.14),
		disc(fWhite, 0.72, 0.22, 0.045),
		disc(fWhite, 0.82, 0.45, 0.045),
		disc(fWhite, 0.72, 0.72, 0.045),
		disc(fWhite, 0.62, 0.5, 0.035)),
	"NZ": hor(fNavy).with(unionCanton(),
		disc(fRed, 0.72, 0.25, 0.05),
		disc(fRed, 0.82, 0.5, 0.05),
		disc(fRed, 0.70, 0.72, 0.05),
		disc(fRed, 0.62, 0.45, 0.05)),

	// The United States: thirteen stripes and the canton. The stars are below
	// a pixel at this size, so the canton is left plain.
	"US": {
		bands: stripes13(),
		motifs: []motif{
			{kind: motifCanton, col: fNavy, x: 0.4, y: 7.0 / 13},
		},
	},
}

func stripes13() []band {
	out := make([]band, 0, 13)
	for i := 0; i < 13; i++ {
		c := fRed
		if i%2 == 1 {
			c = fWhite
		}
		out = append(out, band{col: c})
	}
	return out
}

// flagBox draws the flag for a country code, or the code itself in a chip when
// there is no drawing for it. An empty or unknown code reserves the same space
// and draws nothing, so the addresses beside it do not jump when a check lands.
func (t *Theme) flagBox(code string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		w, h := gtx.Dp(unit.Dp(flagSize.X)), gtx.Dp(unit.Dp(flagSize.Y))
		size := image.Pt(w, h)
		if code == "" {
			return layout.Dimensions{Size: size}
		}
		spec, ok := flags[code]
		if !ok {
			return t.codeChip(code)(gtx)
		}

		r := gtx.Dp(2)
		box := clip.RRect{Rect: image.Rectangle{Max: size}, NE: r, NW: r, SE: r, SW: r}
		stack := box.Push(gtx.Ops)
		spec.draw(gtx, size)
		stack.Pop()

		// A hairline keeps a flag with a white edge from bleeding into the card.
		paint.FillShape(gtx.Ops, alpha(t.C.Text, 0x33), clip.Stroke{
			Path:  box.Path(gtx.Ops),
			Width: float32(gtx.Dp(1)),
		}.Op())
		return layout.Dimensions{Size: size}
	}
}

// codeChip is the fallback: the country code, boxed, at the size of a flag.
func (t *Theme) codeChip(code string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		w, h := gtx.Dp(unit.Dp(flagSize.X)), gtx.Dp(unit.Dp(flagSize.Y))
		size := image.Pt(w, h)
		fillRR(gtx, alpha(t.C.Text, 0x1A), size, gtx.Dp(2))
		gtx.Constraints = layout.Exact(size)
		layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			l := t.text(10, t.C.TextMuted, code)
			l.Font.Weight = font.SemiBold
			return l.Layout(gtx)
		})
		return layout.Dimensions{Size: size}
	}
}

// draw paints the stripes and then the devices over them.
func (f flagSpec) draw(gtx layout.Context, size image.Point) {
	total := float32(0)
	for _, b := range f.bands {
		total += bandWeight(b)
	}
	if total <= 0 {
		return
	}

	// Integer boundaries, so neighbouring stripes meet exactly rather than
	// leaving a seam where two antialiased edges nearly touch.
	span := size.Y
	if f.vert {
		span = size.X
	}
	at, acc := 0, float32(0)
	for _, b := range f.bands {
		acc += bandWeight(b)
		end := int(acc/total*float32(span) + 0.5)
		if end > span {
			end = span
		}
		rect := image.Rect(0, at, size.X, end)
		if f.vert {
			rect = image.Rect(at, 0, end, size.Y)
		}
		if end > at {
			paint.FillShape(gtx.Ops, b.col, clip.Rect(rect).Op())
		}
		at = end
	}

	for _, m := range f.motifs {
		m.draw(gtx, size)
	}
}

func bandWeight(b band) float32 {
	if b.weight == 0 {
		return 1
	}
	return b.weight
}

func (m motif) draw(gtx layout.Context, size image.Point) {
	w, h := float32(size.X), float32(size.Y)
	cx, cy := m.x*w, m.y*h

	switch m.kind {
	case motifDisc:
		fillDisc(gtx, m.col, cx, cy, m.size*h)

	case motifStar:
		fillPoly(gtx, m.col, starPoints(cx, cy, m.size*h, 5))

	case motifHexagram:
		r := m.size * h
		fillPoly(gtx, m.col, triPoints(cx, cy, r, true))
		fillPoly(gtx, m.col, triPoints(cx, cy, r, false))

	case motifDiamond:
		r := m.size * h / 2
		rx := m.size * w / 2
		fillPoly(gtx, m.col, []f32.Point{
			f32.Pt(cx, cy-r), f32.Pt(cx+rx, cy), f32.Pt(cx, cy+r), f32.Pt(cx-rx, cy),
		})

	case motifTriangle:
		fillPoly(gtx, m.col, []f32.Point{
			f32.Pt(0, 0), f32.Pt(m.size*w, h/2), f32.Pt(0, h),
		})

	case motifCrescent:
		// A disc with a second, offset disc of the background colour punched
		// out of it, which is how a crescent this small is best drawn.
		r := m.size * h
		fillDisc(gtx, m.col, cx, cy, r)
		fillDisc(gtx, m.col2, cx+r*0.42, cy, r*0.8)

	case motifNordic:
		// The upright sits towards the hoist, as on every flag of this family.
		x, arm := 0.36*w, 0.22*h
		fillRect(gtx, m.col, x-arm/2, 0, x+arm/2, h)
		fillRect(gtx, m.col, 0, h/2-arm/2, w, h/2+arm/2)
		if m.col2.A != 0 {
			inner := arm * 0.42
			fillRect(gtx, m.col2, x-inner/2, 0, x+inner/2, h)
			fillRect(gtx, m.col2, 0, h/2-inner/2, w, h/2+inner/2)
		}

	case motifCross:
		// Centred, arms stopping short of the edge. Sized to the area it is
		// drawn over, so it works both full width and inside a canton.
		aw, ah := w, h
		if m.x != 0 {
			aw = m.x * w
		}
		if m.y != 0 {
			ah = m.y * h
		}
		arm := 0.16 * ah
		fillRect(gtx, m.col, aw/2-arm, ah*0.1, aw/2+arm, ah*0.9)
		fillRect(gtx, m.col, aw*0.1, ah/2-arm, aw*0.9, ah/2+arm)

	case motifCanton:
		fillRect(gtx, m.col, 0, 0, m.x*w, m.y*h)

	case motifUnion:
		drawUnion(gtx, m.x*w*2, m.y*h*2)

	case motifLeaf:
		fillPoly(gtx, m.col, leafPoints(cx, cy, m.size*h))
	}
}

// drawUnion paints the Union flag into the rectangle from the origin to (w, h),
// which is either the whole box or the canton of a flag that carries it. The
// counterchange of the diagonals is not reproduced: at this size the offset is
// well under a pixel.
func drawUnion(gtx layout.Context, w, h float32) {
	defer clip.Rect(image.Rect(0, 0, int(w+0.5), int(h+0.5))).Push(gtx.Ops).Pop()
	fillRect(gtx, fNavy, 0, 0, w, h)

	diagonals := func(col color.NRGBA, width float32) {
		strokeLine(gtx, col, width, f32.Pt(0, 0), f32.Pt(w, h))
		strokeLine(gtx, col, width, f32.Pt(w, 0), f32.Pt(0, h))
	}
	diagonals(fWhite, 0.30*h)
	diagonals(fRed, 0.12*h)

	cross := func(col color.NRGBA, width float32) {
		fillRect(gtx, col, w/2-width/2, 0, w/2+width/2, h)
		fillRect(gtx, col, 0, h/2-width/2, w, h/2+width/2)
	}
	cross(fWhite, 0.34*h)
	cross(fRed, 0.20*h)
}

// ------------------------------------------------------------- primitives ---

func fillRect(gtx layout.Context, col color.NRGBA, x0, y0, x1, y1 float32) {
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(f32.Pt(x0, y0))
	p.LineTo(f32.Pt(x1, y0))
	p.LineTo(f32.Pt(x1, y1))
	p.LineTo(f32.Pt(x0, y1))
	p.Close()
	paint.FillShape(gtx.Ops, col, clip.Outline{Path: p.End()}.Op())
}

func fillDisc(gtx layout.Context, col color.NRGBA, cx, cy, r float32) {
	rect := image.Rect(int(cx-r+0.5), int(cy-r+0.5), int(cx+r+0.5), int(cy+r+0.5))
	paint.FillShape(gtx.Ops, col, clip.Ellipse(rect).Op(gtx.Ops))
}

func fillPoly(gtx layout.Context, col color.NRGBA, pts []f32.Point) {
	if len(pts) < 3 {
		return
	}
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(pts[0])
	for _, pt := range pts[1:] {
		p.LineTo(pt)
	}
	p.Close()
	paint.FillShape(gtx.Ops, col, clip.Outline{Path: p.End()}.Op())
}

func strokeLine(gtx layout.Context, col color.NRGBA, width float32, a, b f32.Point) {
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(a)
	p.LineTo(b)
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: width}.Op())
}

// starPoints returns the outline of a star with a point upwards.
func starPoints(cx, cy, r float32, points int) []f32.Point {
	const innerRatio = 0.382 // the ratio that makes a five-pointed star look right
	out := make([]f32.Point, 0, points*2)
	for i := 0; i < points*2; i++ {
		rad := r
		if i%2 == 1 {
			rad = r * innerRatio
		}
		ang := -math.Pi/2 + float64(i)*math.Pi/float64(points)
		out = append(out, f32.Pt(
			cx+rad*float32(math.Cos(ang)),
			cy+rad*float32(math.Sin(ang)),
		))
	}
	return out
}

// triPoints returns an equilateral triangle, point up or point down, which is
// what the two halves of a hexagram are.
func triPoints(cx, cy, r float32, up bool) []f32.Point {
	start := -math.Pi / 2
	if !up {
		start = math.Pi / 2
	}
	out := make([]f32.Point, 0, 3)
	for i := 0; i < 3; i++ {
		ang := start + float64(i)*2*math.Pi/3
		out = append(out, f32.Pt(
			cx+r*float32(math.Cos(ang)),
			cy+r*float32(math.Sin(ang)),
		))
	}
	return out
}

// leafPoints is a maple leaf reduced to the few points that still read as one
// at fifteen pixels tall. The coordinates are fractions of the radius, taken
// clockwise from the top point.
var leafOutline = [][2]float32{
	{0, -1}, {0.16, -0.5}, {0.42, -0.62}, {0.36, -0.28}, {0.78, 0.02},
	{0.5, 0.2}, {0.58, 0.44}, {0.2, 0.38}, {0.12, 1}, {-0.12, 1},
	{-0.2, 0.38}, {-0.58, 0.44}, {-0.5, 0.2}, {-0.78, 0.02}, {-0.36, -0.28},
	{-0.42, -0.62}, {-0.16, -0.5},
}

func leafPoints(cx, cy, r float32) []f32.Point {
	out := make([]f32.Point, 0, len(leafOutline))
	for _, p := range leafOutline {
		out = append(out, f32.Pt(cx+p[0]*r, cy+p[1]*r))
	}
	return out
}
