package ui

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
)

// hoverHarness lays a widget out twice through a real input router, moving the
// pointer over it in between, so the second pass sees Hovered() report true.
// Gio only knows what is hovered once a frame has told it where the handlers
// are, which is why one pass is not enough.
type hoverHarness struct {
	router input.Router
	ops    op.Ops
}

func (h *hoverHarness) gtx(w, hgt int) layout.Context {
	h.ops.Reset()
	return layout.Context{
		Ops:         &h.ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(w, hgt)},
		Source:      h.router.Source(),
	}
}

// layoutOnce draws the widget and hands the frame to the router.
func (h *hoverHarness) layoutOnce(wd layout.Widget, w, hgt int) layout.Dimensions {
	gtx := h.gtx(w, hgt)
	dims := wd(gtx)
	h.router.Frame(gtx.Ops)
	return dims
}

// hover moves the pointer to a position and lays out again, returning the
// dimensions reported while hovered.
func (h *hoverHarness) hover(wd layout.Widget, w, hgt int, at image.Point) layout.Dimensions {
	h.layoutOnce(wd, w, hgt)
	h.router.Queue(pointer.Event{
		Kind:     pointer.Move,
		Source:   pointer.Mouse,
		Position: f32.Pt(float32(at.X), float32(at.Y)),
	})
	return h.layoutOnce(wd, w, hgt)
}

// An icon action has to stay square, or a row of them next to the edit and
// delete buttons would sit at mismatched widths.
func TestIconActionIsSquare(t *testing.T) {
	th := NewTheme()
	var click widget.Clickable
	var h hoverHarness

	dims := h.layoutOnce(th.iconAction(&click, iconAdd, btnPrimary, "Add rule"), 400, 200)
	if dims.Size.X != dims.Size.Y {
		t.Errorf("icon action is %dx%d, want a square", dims.Size.X, dims.Size.Y)
	}
	if dims.Size.X == 0 {
		t.Fatal("icon action measured as nothing")
	}
}

// The point of the change: these controls should take far less room than the
// words they replaced.
func TestIconActionIsNarrowerThanTheTextButton(t *testing.T) {
	th := NewTheme()
	var iconClick, textClick widget.Clickable
	var h hoverHarness

	icon := h.layoutOnce(th.iconAction(&iconClick, iconAdd, btnPrimary, "Add proxy"), 400, 200)
	text := h.layoutOnce(th.button(&textClick, btnPrimary, "Add proxy"), 400, 200)
	if icon.Size.X >= text.Size.X {
		t.Errorf("icon action is %d wide, the text button was %d; it should be smaller",
			icon.Size.X, text.Size.X)
	}
}

// The label appears on hover. It must not push anything around when it does,
// or a header would jump every time the pointer crossed it.
func TestTooltipDoesNotChangeTheLayout(t *testing.T) {
	th := NewTheme()
	var click widget.Clickable
	var h hoverHarness
	w := th.iconAction(&click, iconProbe, btnGhost, "Test")

	cold := h.layoutOnce(w, 400, 200)
	warm := h.hover(w, 400, 200, image.Pt(cold.Size.X/2, cold.Size.Y/2))
	if !click.Hovered() {
		t.Fatal("the harness did not manage to hover the button")
	}
	if warm.Size != cold.Size {
		t.Errorf("hovered size %v, unhovered %v; the tooltip must not take space",
			warm.Size, cold.Size)
	}
}

// These buttons all sit at the right-hand edge of a header or a row, so the
// label has to hang back to the left of them. Centring it would push it off
// the window.
func TestTooltipHangsBelowAndLeftOfTheButton(t *testing.T) {
	th := NewTheme()
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 200)},
	}

	if got := th.tooltip(gtx, image.Pt(36, 36), ""); got != (image.Rectangle{}) {
		t.Errorf("an empty label drew %v, want nothing", got)
	}

	btn := image.Pt(36, 36)
	r := th.tooltip(gtx, btn, "Check address")
	if r.Dx() == 0 || r.Dy() == 0 {
		t.Fatalf("tooltip measured as %v", r)
	}
	if r.Max.X != btn.X {
		t.Errorf("tooltip right edge at %d, want it flush with the button's %d", r.Max.X, btn.X)
	}
	if r.Min.X >= 0 {
		t.Errorf("tooltip starts at x=%d; a label longer than the button must hang to its left", r.Min.X)
	}
	if r.Min.Y <= btn.Y {
		t.Errorf("tooltip top at y=%d, want it clear of the button's %d", r.Min.Y, btn.Y)
	}

	// A short label still cannot end up wider than its text needs.
	if short := th.tooltip(gtx, btn, "Test"); short.Dx() >= r.Dx() {
		t.Errorf("the short label measured %d wide, the long one %d", short.Dx(), r.Dx())
	}
}

// The Test button lives inside a scrolling list, where its tooltip is recorded
// through the list's own macros. Laying the whole page out with the pointer on
// that button is the cheapest way to catch a mistake in that path.
func TestProxiesPageLaysOutWithATooltipShowing(t *testing.T) {
	a := newTestApp(t)
	for i := range a.lists {
		a.lists[i].Axis = layout.Vertical
	}
	a.proxyRows = make([]rowClicks, len(a.cfg.Proxies))
	a.ruleRows = make([]rowClicks, 8)

	var h hoverHarness
	page := func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = gtx.Constraints.Max
		return a.proxiesPage(gtx)
	}
	// Over the Test button of the first row: near the right-hand edge, a little
	// way down from the header.
	h.hover(page, 900, 600, image.Pt(770, 150))
	if len(a.proxyRows) != len(a.cfg.Proxies) {
		t.Fatalf("the page rebuilt its rows unexpectedly")
	}
}

// The dashboard header carries no buttons now, so it must still lay out and
// leave the title where it was.
func TestDashboardHeaderHasNoActions(t *testing.T) {
	a := newTestApp(t)
	var h hoverHarness

	withActions := h.layoutOnce(a.header("Dashboard", "sub", a.th.button(&a.addRule, btnGhost, "Edit rules")), 900, 200)
	plain := h.layoutOnce(a.header("Dashboard", "sub"), 900, 200)
	if plain.Size.Y > withActions.Size.Y {
		t.Errorf("the header grew to %d after losing its button, was %d", plain.Size.Y, withActions.Size.Y)
	}
	if plain.Size.X != 900 {
		t.Errorf("header width = %d, want the full 900", plain.Size.X)
	}
}
