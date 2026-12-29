package ui

import (
	"encoding/base64"
	"image"
	"image/color"
	"math"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
)

// The power card sits on a dot map of the world carrying the route the traffic
// takes: a pin on the machine's own country, a pin on the proxy's, and a dashed
// line between them that runs while the engine is carrying traffic and stands
// still when it is not.
//
// Two countries can be a few degrees apart, which at world scale is two dots on
// top of each other, so the map is scaled up until the pair is far enough apart
// to read as two places. The grid is stored finer than it is ever drawn so that
// zooming in takes more of it rather than spreading the same dots out.
//
// The dots are baked into an image and cached. Thousands of them redrawn as
// discs on every frame would cost far more than one textured rectangle, and the
// field only changes when the window is resized or the route moves.

// worldAspect is the shape of the grid, which the map is always drawn at so
// that the continents keep their proportions.
const worldAspect = float32(worldCols) / float32(worldRows)

// The map is laid out around the power ring in the middle of the card.
const (
	// ringClear is half the ring plus a little air: the map keeps the pins
	// outside this from the card's centre.
	ringClear = unit.Dp(98)
	// pinMargin is the gap kept between a pin and the card's edge.
	pinMargin = unit.Dp(24)
	// dotPitch is how far apart the dots are drawn, whatever the zoom.
	dotPitch = unit.Dp(5.5)
	// nearPins and farPins bound how far apart a pair is pulled.
	nearPins = unit.Dp(90)
	farPins  = unit.Dp(200)
	// maxZoom bounds how far a close pair pulls the map in. Past about three
	// the grid has no more detail to give and the dots start to spread out,
	// which is a fair trade for neighbouring countries that would otherwise be
	// one dot.
	maxZoom = 6.0
	// worldMinHeight keeps the map from being squeezed into a sliver on a
	// short card; below it the map is left out.
	worldMinHeight = unit.Dp(90)
)

// worldLandBits is the grid unpacked once at start-up.
var worldLandBits = decodeLand()

func decodeLand() []bool {
	raw, err := base64.StdEncoding.DecodeString(worldLand)
	if err != nil {
		return nil
	}
	out := make([]bool, worldCols*worldRows)
	for i := range out {
		if i/8 < len(raw) {
			out[i] = raw[i/8]&(1<<(7-uint(i%8))) != 0
		}
	}
	return out
}

// placement is where the world sits behind the card and at what scale. The
// whole world is mapW by mapH pixels with its top-left corner at (ox, oy), and
// the meridian at the middle of it is centre. Only a card-sized window of that
// is ever drawn.
type placement struct {
	mapW, mapH float32
	ox, oy     float32
	centre     float32
	// step is how many grid cells one drawn dot stands for, which keeps the
	// dots the same size on screen at every zoom.
	step int
}

// at projects a longitude and latitude onto the card.
func (p placement) at(lon, lat float32) f32.Point {
	east := wrapLon(lon - p.centre + 180)
	if east < 0 {
		east += 360
	}
	return f32.Pt(
		p.ox+east/360*p.mapW,
		p.oy+(worldLatTop-lat)/(worldLatTop-worldLatBot)*p.mapH,
	)
}

func wrapLon(lon float32) float32 {
	for lon > 180 {
		lon -= 360
	}
	for lon < -180 {
		lon += 360
	}
	return lon
}

// planMap works out the scale and the turn of the map from the route it has to
// show. It answers the placement plus where each end of the route landed.
//
// Longitude wraps, so turning the map to bring a country out from behind the
// ring is an ordinary choice of projection centre rather than a distortion: the
// map stays a correct world map, drawn about a different meridian.
func planMap(gtx layout.Context, avail image.Point, from, to string) (p placement, a, b f32.Point, hasA, hasB bool) {
	availW, availH := float32(avail.X), float32(avail.Y)

	// The world at zoom one, fitted inside the card.
	baseW := availW
	baseH := baseW / worldAspect
	if baseH > availH {
		baseH = availH
		baseW = baseH * worldAspect
	}

	pa, hasA := countryPoint(from)
	pb, hasB := countryPoint(to)
	if hasA && hasB && from == to {
		// One country, one place: the second pin would sit exactly on the
		// first and the line would have nowhere to go.
		hasA = false
	}
	if !hasA && !hasB {
		p = placement{mapW: baseW, mapH: baseH, ox: (availW - baseW) / 2, oy: (availH - baseH) / 2}
		p.step = pitchStep(gtx, p.mapW)
		return p, a, b, false, false
	}
	// A route with one end known is drawn as a single pin, centred on itself.
	only := pb
	if !hasB {
		only = pa
	}
	if !hasA || !hasB {
		pa, pb = only, only
	}

	// The separation of the pair, taking the shorter way round the world.
	du := wrapLon(pb[0]-pa[0]) / 360
	dv := (pa[1] - pb[1]) / (worldLatTop - worldLatBot)
	sep := float32(math.Hypot(float64(du*baseW), float64(dv*baseH)))

	// Room to the left of the ring, which is where a pair that fits goes.
	room := availW/2 - float32(gtx.Dp(ringClear)) - float32(gtx.Dp(pinMargin))
	want := clampF(room*0.6, float32(gtx.Dp(nearPins)), float32(gtx.Dp(farPins)))
	zoom := float32(1)
	if hasA && hasB && sep > 0.5 {
		zoom = clampF(want/sep, 1, maxZoom)
	}

	p.mapW, p.mapH = baseW*zoom, baseH*zoom
	p.ox = (availW - p.mapW) / 2
	p.step = pitchStep(gtx, p.mapW)

	// Put the middle of the route beside the ring when the pair is narrow
	// enough to fit in the space there, and across the card when it is not, in
	// which case the pair brackets the ring and the line runs behind it.
	margin := float32(gtx.Dp(pinMargin))
	spread := absF(du) * p.mapW
	anchorX := availW / 2
	if window := availW/2 - float32(gtx.Dp(ringClear)) - margin; spread <= window {
		anchorX = margin + window/2
	}
	anchorY := availH / 2

	midLon := pa[0] + wrapLon(pb[0]-pa[0])/2
	midLat := (pa[1] + pb[1]) / 2
	p.centre = wrapLon(midLon + 180 - (anchorX-p.ox)/p.mapW*360)

	// The map is taller than the card once it is scaled up, so it is slid to
	// bring the route into view, but never far enough to show a blank band.
	if p.mapH <= availH {
		p.oy = (availH - p.mapH) / 2
	} else {
		v := (worldLatTop - midLat) / (worldLatTop - worldLatBot)
		p.oy = clampF(anchorY-v*p.mapH, availH-p.mapH, 0)
	}

	return p, p.at(pa[0], pa[1]), p.at(pb[0], pb[1]), hasA, hasB
}

// pitchStep picks how many grid cells to skip so that dots land about dotPitch
// apart however far the map is zoomed in.
func pitchStep(gtx layout.Context, mapW float32) int {
	cell := mapW / worldCols
	if cell <= 0 {
		return 1
	}
	step := int(float32(gtx.Dp(dotPitch))/cell + 0.5)
	if step < 1 {
		step = 1
	}
	if step > 8 {
		step = 8
	}
	return step
}

// worldMap holds the baked dot layer. The zero value is ready to use, and it
// is only ever touched from the interface goroutine.
type worldMap struct {
	op    paint.ImageOp
	size  image.Point
	col   color.NRGBA
	place placement
	// ok is false until a layer has been baked, so that the zero value is not
	// mistaken for one of size zero.
	ok bool
}

// layout paints the dots for a placement, baking them again only when
// something about the picture has actually changed.
func (m *worldMap) layout(gtx layout.Context, size image.Point, p placement, col color.NRGBA) {
	if size.X < 8 || size.Y < 8 {
		return
	}
	if !m.ok || m.size != size || m.col != col || m.place != p {
		m.op = paint.NewImageOp(bakeDots(size, p, col))
		m.size, m.col, m.place, m.ok = size, col, p, true
	}
	m.op.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

// bakeDots draws the visible part of the grid into a card-sized image. Only the
// window that shows is drawn, so zooming in costs no more than zooming out.
func bakeDots(size image.Point, p placement, col color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rectangle{Max: size})
	if len(worldLandBits) == 0 || p.mapW <= 0 {
		return img
	}
	cell := p.mapW / worldCols
	r := float64(cell) * float64(p.step) * 0.34
	if r < 0.55 {
		r = 0.55
	}
	// The column of the grid that the left edge of the image shows.
	shift := int(p.centre/(360.0/worldCols)+0.5+worldCols) % worldCols

	for row := 0; row < worldRows; row += p.step {
		y := float64(p.oy) + (float64(row)+float64(p.step)/2)*float64(cell)
		if y < -r || y > float64(size.Y)+r {
			continue
		}
		for c := 0; c < worldCols; c += p.step {
			x := float64(p.ox) + (float64(c)+float64(p.step)/2)*float64(cell)
			if x < -r || x > float64(size.X)+r {
				continue
			}
			if !blockHasLand(row, (c+shift)%worldCols, p.step) {
				continue
			}
			stampDot(img, x, y, r, col)
		}
	}
	return img
}

// blockHasLand reports whether any cell of a step by step block is land, so
// that scaling down keeps the coastlines and the islands instead of dropping
// whichever cells the sampling happened to miss.
func blockHasLand(row, col, step int) bool {
	for dr := 0; dr < step; dr++ {
		r := row + dr
		if r >= worldRows {
			break
		}
		for dc := 0; dc < step; dc++ {
			if worldLandBits[r*worldCols+(col+dc)%worldCols] {
				return true
			}
		}
	}
	return false
}

// stampDot paints one antialiased dot. Coverage is taken from the distance to
// the centre, which is smooth enough at this size and far cheaper than
// sampling.
func stampDot(img *image.NRGBA, cx, cy, r float64, col color.NRGBA) {
	x0, x1 := int(cx-r-1), int(cx+r+1)
	y0, y1 := int(cy-r-1), int(cy+r+1)
	b := img.Bounds()
	for y := max(y0, b.Min.Y); y <= min(y1, b.Max.Y-1); y++ {
		for x := max(x0, b.Min.X); x <= min(x1, b.Max.X-1); x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			cov := r + 0.5 - d
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			a := uint8(float64(col.A)*cov + 0.5)
			p := img.PixOffset(x, y)
			if a <= img.Pix[p+3] {
				continue
			}
			img.Pix[p+0] = col.R
			img.Pix[p+1] = col.G
			img.Pix[p+2] = col.B
			img.Pix[p+3] = a
		}
	}
}

// pin is a lit point on the map.
func (t *Theme) pin(gtx layout.Context, at f32.Point, col color.NRGBA, lit bool) {
	c := image.Pt(int(at.X+0.5), int(at.Y+0.5))
	if lit {
		circle(gtx, alpha(col, 0x14), c, gtx.Dp(19))
		circle(gtx, alpha(col, 0x26), c, gtx.Dp(12))
	}
	circle(gtx, alpha(col, 0x4A), c, gtx.Dp(7))
	circle(gtx, col, c, gtx.Dp(3))
	circle(gtx, lighten(col, 50), c, gtx.Dp(1))
}

// Route dashes, in device-independent pixels and pixels per second.
const (
	dashLen   = unit.Dp(7)
	dashGap   = unit.Dp(6)
	dashWidth = unit.Dp(1.5)
	dashSpeed = unit.Dp(26)
	// routeBow is how far the line arcs away from the straight path, as a
	// fraction of its length. A flat line between two points on a map reads as
	// a rule rather than as a route.
	routeBow = 0.16
)

// route draws the dashed line from a to b, with the dashes offset by phase so
// that advancing it walks them from one end to the other.
func (t *Theme) route(gtx layout.Context, a, b f32.Point, col color.NRGBA, phase float32) {
	pts := arcPoints(a, b)
	if len(pts) < 2 {
		return
	}
	runs := dashRuns(pts, float32(gtx.Dp(dashLen)), float32(gtx.Dp(dashGap)), phase)
	if len(runs) == 0 {
		return
	}
	var path clip.Path
	path.Begin(gtx.Ops)
	for _, run := range runs {
		path.MoveTo(run[0])
		for _, p := range run[1:] {
			path.LineTo(p)
		}
	}
	paint.FillShape(gtx.Ops, col, clip.Stroke{
		Path:  path.End(),
		Width: float32(gtx.Dp(dashWidth)),
	}.Op())
}

// dashRuns walks a sampled line and returns the stretches of it that fall
// inside a dash. Advancing the phase slides the pattern along the line, which
// is the whole of the animation; it runs negative so that the dashes travel
// from the first point towards the last.
func dashRuns(pts []f32.Point, dash, gap, phase float32) [][]f32.Point {
	period := dash + gap
	if len(pts) < 2 || dash <= 0 || period <= 0 {
		return nil
	}
	var (
		runs [][]f32.Point
		cur  []f32.Point
		trav float32
	)
	for i := 1; i < len(pts); i++ {
		seg := dist(pts[i-1], pts[i])
		if seg <= 0 {
			continue
		}
		// Where this stretch starts within the pattern. The remainder is
		// brought back into range because the phase runs negative.
		m := float32(math.Mod(float64(trav+phase), float64(period)))
		if m < 0 {
			m += period
		}
		if m < dash {
			if cur == nil {
				cur = []f32.Point{pts[i-1]}
			}
			cur = append(cur, pts[i])
		} else if cur != nil {
			runs = append(runs, cur)
			cur = nil
		}
		trav += seg
	}
	if cur != nil {
		runs = append(runs, cur)
	}
	return runs
}

// arcPoints samples the bowed line between two points. The step is short
// enough that the dashes land within a pixel of the right length.
func arcPoints(a, b f32.Point) []f32.Point {
	d := dist(a, b)
	if d < 1 {
		return nil
	}
	// Control point of a quadratic, pushed off the midpoint at right angles to
	// the line and always towards the top of the card, so the arc never dips
	// into the text below.
	nx, ny := -(b.Y-a.Y)/d, (b.X-a.X)/d
	if ny > 0 {
		nx, ny = -nx, -ny
	}
	bow := d * routeBow
	cx := (a.X+b.X)/2 + nx*bow
	cy := (a.Y+b.Y)/2 + ny*bow

	n := int(d / 3)
	if n < 8 {
		n = 8
	}
	if n > 160 {
		n = 160
	}
	out := make([]f32.Point, 0, n+1)
	for i := 0; i <= n; i++ {
		t := float32(i) / float32(n)
		u := 1 - t
		out = append(out, f32.Pt(
			u*u*a.X+2*u*t*cx+t*t*b.X,
			u*u*a.Y+2*u*t*cy+t*t*b.Y,
		))
	}
	return out
}

func dist(a, b f32.Point) float32 {
	return float32(math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y)))
}

func clampF(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func absF(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// smallPoints fills in places the 1:110m source leaves out because they are
// too small to draw at that scale. Several of them are among the most common
// places to rent a proxy from, so a missing point would be noticed.
var smallPoints = map[string][2]float32{
	"SG": {103.82, 1.35},  // Singapore
	"HK": {114.17, 22.32}, // Hong Kong
	"MO": {113.55, 22.2},  // Macau
	"MC": {7.42, 43.74},   // Monaco
	"MT": {14.43, 35.9},   // Malta
	"LI": {9.55, 47.16},   // Liechtenstein
	"AD": {1.52, 42.51},   // Andorra
	"SM": {12.46, 43.94},  // San Marino
	"BH": {50.55, 26.07},  // Bahrain
	"GI": {-5.35, 36.14},  // Gibraltar
	"JE": {-2.13, 49.21},  // Jersey
	"IM": {-4.55, 54.24},  // Isle of Man
	"CW": {-68.99, 12.17}, // Curacao
	"KY": {-81.25, 19.31}, // Cayman Islands
	"MU": {57.55, -20.28}, // Mauritius
	"SC": {55.49, -4.68},  // Seychelles
	"BB": {-59.54, 13.19}, // Barbados
}

// countryPoint is the generated table with the small places added.
func countryPoint(code string) ([2]float32, bool) {
	if code == "" {
		return [2]float32{}, false
	}
	if p, ok := worldPoints[code]; ok {
		return p, true
	}
	p, ok := smallPoints[code]
	return p, ok
}

// worldDotColour is the colour of the land, faint enough that the card's text
// still reads over it.
func (t *Theme) worldDotColour() color.NRGBA { return alpha(t.C.Text, 0x24) }

// route is the pair of countries the map draws: where the traffic starts and
// where it comes out. Either end can be unknown, which is what an address
// check that has not run or did not answer leaves behind.
type route struct {
	from, to string
	// live is set while the engine is carrying traffic, which is what decides
	// whether the line moves and whether the far end is lit.
	live bool
}

func (a *App) mapRoute(running bool) route {
	a.mu.Lock()
	defer a.mu.Unlock()
	return route{from: a.directCC, to: a.proxyCC, live: running}
}

// exitColour is green while traffic is being carried and amber when it is not,
// which is the same language the ring and the pill speak.
func (t *Theme) exitColour(live bool) color.NRGBA {
	if live {
		return t.C.Green
	}
	return t.C.Amber
}

// drawWorld paints the map, the two pins and the line between them into a box
// of the given size, and reports whether it wants to be called again soon
// because the dashes are moving.
func (a *App) drawWorld(gtx layout.Context, size image.Point, r route) bool {
	t := a.th
	p, from, to, hasFrom, hasTo := planMap(gtx, size, r.from, r.to)
	a.world.layout(gtx, size, p, t.worldDotColour())

	exit := t.exitColour(r.live)
	if hasFrom && hasTo {
		// The dashes run from the machine to the exit, so a glance at the card
		// says which way round the route is. The clock starts at the first
		// frame that needs it: an absolute time would lose the precision the
		// phase needs long before it was ever read.
		phase := float32(0)
		if r.live {
			if a.animFrom.IsZero() {
				a.animFrom = gtx.Now
			}
			phase = -float32(gtx.Dp(dashSpeed)) * float32(gtx.Now.Sub(a.animFrom).Seconds())
		}
		t.route(gtx, from, to, alpha(exit, 0xC0), phase)
		t.pin(gtx, from, t.C.TextMuted, false)
		t.pin(gtx, to, exit, r.live)
		return r.live
	}
	if hasTo {
		t.pin(gtx, to, exit, r.live)
	} else if hasFrom {
		t.pin(gtx, from, t.C.TextMuted, false)
	}
	return false
}
