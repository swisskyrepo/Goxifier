package ui

import (
	"image"
	"math"
	"testing"

	"gioui.org/f32"
)

func TestLandGridDecodes(t *testing.T) {
	if got, want := len(worldLandBits), worldCols*worldRows; got != want {
		t.Fatalf("grid has %d cells, want %d", got, want)
	}
	land := 0
	for _, b := range worldLandBits {
		if b {
			land++
		}
	}
	// Land is a little under a third of the world once the poles are cropped.
	// A grid that decoded wrongly would be far off this.
	if frac := float64(land) / float64(len(worldLandBits)); frac < 0.2 || frac > 0.4 {
		t.Errorf("land covers %.1f%% of the grid, which is not plausible", frac*100)
	}

	// A few places that are unambiguously one or the other.
	cases := []struct {
		name     string
		lon, lat float32
		want     bool
	}{
		{"the Sahara", 10, 22, true},
		{"central Siberia", 100, 62, true},
		{"the Amazon", -60, -5, true},
		{"the middle of the Pacific", -140, 0, false},
		{"the South Atlantic", -20, -40, false},
		{"the middle of the Indian Ocean", 75, -30, false},
	}
	for _, c := range cases {
		col := int((c.lon + 180) / 360 * worldCols)
		row := int((worldLatTop - c.lat) / (worldLatTop - worldLatBot) * worldRows)
		if got := worldLandBits[row*worldCols+col]; got != c.want {
			t.Errorf("%s: land = %v, want %v", c.name, got, c.want)
		}
	}
}

// Every country a flag can be drawn for should also have somewhere to put a
// pin, or the map would stay blank for an exit the card is showing.
func TestEveryFlagCountryHasAPoint(t *testing.T) {
	for code := range flags {
		if _, ok := countryPoint(code); !ok {
			t.Errorf("%s has a flag but no point on the map", code)
		}
	}
}

// The pins have to end up on the card, clear of the power ring in the middle
// of it, and far enough apart to read as two places. That has to hold for
// neighbours as much as for opposite ends of the world, and in the smallest
// window as much as a wide one.
func TestBothPinsLandClearOfTheRing(t *testing.T) {
	pairs := [][2]string{
		{"FR", "IE"}, // neighbours: only the zoom separates them
		{"FR", "NL"},
		{"FR", "CH"},
		{"FR", "US"},
		{"FR", "SG"},
		{"US", "JP"},
		{"NZ", "GB"}, // nearly antipodal, and across the date line
		{"JP", "US"},
		{"ZA", "FI"}, // almost the same meridian, half the world apart in latitude
		{"BR", "AU"},
	}
	sizes := []image.Point{{X: 676, Y: 315}, {X: 1090, Y: 330}, {X: 1500, Y: 360}}

	for _, size := range sizes {
		for _, pair := range pairs {
			gtx := exactGtx(size.X, size.Y)
			p, a, b, hasA, hasB := planMap(gtx, size, pair[0], pair[1])
			if !hasA || !hasB {
				t.Fatalf("%s->%s at %v: a pin is missing", pair[0], pair[1], size)
			}
			centre := f32.Pt(float32(size.X)/2, float32(size.Y)/2)
			clear := float32(gtx.Dp(ringClear))
			for _, pin := range []struct {
				name string
				at   f32.Point
			}{{pair[0], a}, {pair[1], b}} {
				if pin.at.X < 0 || pin.at.X > float32(size.X) ||
					pin.at.Y < 0 || pin.at.Y > float32(size.Y) {
					t.Errorf("%s->%s at %v: the %s pin fell off the card at %v",
						pair[0], pair[1], size, pin.name, pin.at)
				}
				if d := dist(pin.at, centre); d < clear {
					t.Errorf("%s->%s at %v: the %s pin is %.0f from the middle, inside the ring at %.0f",
						pair[0], pair[1], size, pin.name, d, clear)
				}
			}
			if d := dist(a, b); d < float32(gtx.Dp(40)) {
				t.Errorf("%s->%s at %v: the pins are only %.0f apart", pair[0], pair[1], size, d)
			}
			if p.mapW <= 0 || p.mapH <= 0 {
				t.Errorf("%s->%s at %v: the map has no size", pair[0], pair[1], size)
			}
		}
	}
}

// Two addresses in one country are one place at this resolution, so the map
// draws a single pin rather than two on top of each other with a line between
// them that has nowhere to go.
func TestOneCountryDrawsOnePin(t *testing.T) {
	gtx := exactGtx(900, 320)
	_, _, _, hasA, hasB := planMap(gtx, image.Pt(900, 320), "FR", "FR")
	if hasA {
		t.Error("both ends were drawn for a route inside one country")
	}
	if !hasB {
		t.Error("no pin at all was drawn for a route inside one country")
	}
}

// An unknown country at either end leaves that end off rather than putting a
// pin somewhere arbitrary.
func TestUnknownCountriesAreLeftOff(t *testing.T) {
	gtx := exactGtx(900, 320)
	size := image.Pt(900, 320)
	if _, _, _, hasA, hasB := planMap(gtx, size, "FR", ""); !hasA || hasB {
		t.Errorf("a route with no exit drew from=%v to=%v, want from only", hasA, hasB)
	}
	if _, _, _, hasA, hasB := planMap(gtx, size, "", "IE"); hasA || !hasB {
		t.Errorf("a route with no origin drew from=%v to=%v, want to only", hasA, hasB)
	}
	if _, _, _, hasA, hasB := planMap(gtx, size, "XX", "ZZ"); hasA || hasB {
		t.Errorf("unknown codes drew from=%v to=%v, want neither", hasA, hasB)
	}
}

// Zooming in has to take more of the grid rather than spreading the same dots
// further apart, or a close pair would be drawn over a handful of huge dots.
func TestZoomTakesMoreOfTheGrid(t *testing.T) {
	gtx := exactGtx(1090, 330)
	size := image.Pt(1090, 330)
	far, _, _, _, _ := planMap(gtx, size, "US", "JP")
	near, _, _, _, _ := planMap(gtx, size, "FR", "IE")
	if near.mapW <= far.mapW {
		t.Errorf("neighbouring countries did not zoom in: %.0f vs %.0f", near.mapW, far.mapW)
	}
	if near.step >= far.step {
		t.Errorf("zooming in did not take a finer sample: step %d vs %d", near.step, far.step)
	}
	// However far it zooms, the dots stay in the range the map is drawn for.
	// The upper end is only reached once the grid is being sampled cell by
	// cell and there is nothing finer to take.
	for _, p := range []placement{far, near} {
		pitch := p.mapW / worldCols * float32(p.step)
		if pitch < float32(gtx.Dp(3)) || pitch > float32(gtx.Dp(12)) {
			t.Errorf("dots land %.1f apart, which is outside the range the map is drawn for", pitch)
		}
	}
}

// The dashes have to keep their pattern whichever way the phase has run, and
// the phase runs negative.
func TestArcSamplesTheWholeLine(t *testing.T) {
	a, b := f32.Pt(100, 200), f32.Pt(400, 120)
	pts := arcPoints(a, b)
	if len(pts) < 8 {
		t.Fatalf("the arc has only %d points", len(pts))
	}
	if pts[0] != a || pts[len(pts)-1] != b {
		t.Errorf("the arc runs from %v to %v, want %v to %v", pts[0], pts[len(pts)-1], a, b)
	}
	// It bows away from the straight line, upwards.
	mid := pts[len(pts)/2]
	straight := f32.Pt((a.X+b.X)/2, (a.Y+b.Y)/2)
	if mid.Y >= straight.Y {
		t.Errorf("the arc bows to %v, which is not above the straight line at %v", mid, straight)
	}
	if off := math.Abs(float64(mid.Y - straight.Y)); off < 5 {
		t.Errorf("the arc is only %.1f off the straight line, which will not read as a curve", off)
	}
}

// The dashes have to be a pattern rather than a solid line, and the phase has
// to move them along it: that movement is the whole of the animation.
func TestDashesMarchAlongTheLine(t *testing.T) {
	pts := arcPoints(f32.Pt(60, 300), f32.Pt(560, 180))
	const dash, gap = 7, 6

	at := func(phase float32) []float32 {
		var starts []float32
		for _, run := range dashRuns(pts, dash, gap, phase) {
			starts = append(starts, run[0].X)
		}
		return starts
	}

	still := at(0)
	if len(still) < 5 {
		t.Fatalf("the line broke into %d dashes, want several", len(still))
	}
	// Covered length must be about the dash share of the whole, or the pattern
	// is not a pattern.
	covered := float32(0)
	for _, run := range dashRuns(pts, dash, gap, 0) {
		for i := 1; i < len(run); i++ {
			covered += dist(run[i-1], run[i])
		}
	}
	total := float32(0)
	for i := 1; i < len(pts); i++ {
		total += dist(pts[i-1], pts[i])
	}
	if frac := covered / total; frac < 0.35 || frac > 0.7 {
		t.Errorf("dashes cover %.0f%% of the line, want about half", frac*100)
	}

	// A step of the phase moves every dash the same way along the line.
	moved := at(-3)
	if len(moved) != len(still) {
		t.Skip("the step crossed a dash boundary, which is not what this checks")
	}
	for i := range still {
		if moved[i] <= still[i] {
			t.Fatalf("dash %d did not travel: %.1f then %.1f", i, still[i], moved[i])
		}
	}

	// A whole period brings the pattern back to where it started.
	for i, x := range at(-(dash + gap)) {
		if i < len(still) && math.Abs(float64(x-still[i])) > 2 {
			t.Errorf("after a full period dash %d sits at %.1f, want about %.1f", i, x, still[i])
		}
	}
}

func TestPowerCardDraws(t *testing.T) {
	a := newTestApp(t)
	a.power = newPowerButton()
	a.directCC, a.proxyCC = "FR", "IE"
	for _, running := range []bool{false, true} {
		gtx := exactGtx(900, 400)
		if dims := a.powerCard(running, false)(gtx); dims.Size.X == 0 {
			t.Error("the power card drew nothing")
		}
	}
}

// A card too small for a map must not try to bake one.
func TestPowerCardSurvivesATinyBox(t *testing.T) {
	a := newTestApp(t)
	a.power = newPowerButton()
	gtx := exactGtx(40, 30)
	gtx.Constraints.Min = image.Point{}
	a.powerCard(false, false)(gtx)
}
