package ui

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"

	"goxifier/internal/config"
)

// click presses and releases the pointer at a position, laying the widget out
// on either side of it so that the router knows where the handlers are and the
// widget gets to see the click on the following frame.
func (h *hoverHarness) click(wd layout.Widget, w, hgt int, at image.Point) {
	h.layoutOnce(wd, w, hgt)
	pos := f32.Pt(float32(at.X), float32(at.Y))
	h.router.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pos},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary},
	)
	h.layoutOnce(wd, w, hgt)
}

// eyeAt is where the eye sits in a field of the given size: the last line of
// the field, inside the right-hand padding.
func eyeAt(dims layout.Dimensions) image.Point {
	return image.Pt(dims.Size.X-24, dims.Size.Y-20)
}

func TestEyeTogglesTheMask(t *testing.T) {
	th := NewTheme()
	var ed widget.Editor
	ed.SingleLine = true
	ed.SetText("hunter2")
	ed.Mask = secretMask
	var show widget.Clickable
	var h hoverHarness
	w := th.secretField(&ed, &show, "Password", "")

	dims := h.layoutOnce(w, 300, 200)
	if ed.Mask != secretMask {
		t.Fatal("the field did not start hidden")
	}

	h.click(w, 300, 200, eyeAt(dims))
	if ed.Mask != 0 {
		t.Fatalf("after clicking the eye the mask is %q, want the text shown", ed.Mask)
	}
	// The text itself is untouched: only how it is drawn changed.
	if got := ed.Text(); got != "hunter2" {
		t.Errorf("the password became %q", got)
	}

	h.click(w, 300, 200, eyeAt(dims))
	if ed.Mask != secretMask {
		t.Errorf("clicking again left the mask %q, want it hidden", ed.Mask)
	}
}

// A click anywhere else in the field belongs to the editor, not to the eye.
func TestClickingTheTextDoesNotRevealIt(t *testing.T) {
	th := NewTheme()
	var ed widget.Editor
	ed.SingleLine = true
	ed.SetText("hunter2")
	ed.Mask = secretMask
	var show widget.Clickable
	var h hoverHarness
	w := th.secretField(&ed, &show, "Password", "")

	dims := h.layoutOnce(w, 300, 200)
	h.click(w, 300, 200, image.Pt(40, dims.Size.Y-20))
	if ed.Mask != secretMask {
		t.Error("clicking in the text revealed the password")
	}
}

// The eye must not make the password field taller than the username field
// beside it, or the row goes ragged. That has to hold at every scale, since
// the icon and the line of text are measured by different rules.
func TestSecretFieldMatchesAPlainFieldsHeight(t *testing.T) {
	th := NewTheme()
	for _, scale := range []float32{1, 1.25, 1.5, 2, 3} {
		var plain, secret widget.Editor
		plain.SingleLine, secret.SingleLine = true, true
		secret.Mask = secretMask
		var show widget.Clickable

		var h hoverHarness
		gtx := h.gtx(400, 200)
		gtx.Metric = unit.Metric{PxPerDp: scale, PxPerSp: scale}
		a := th.field(&plain, "Username", "leave empty if not required")(gtx)
		b := th.secretField(&secret, &show, "Password", "")(gtx)
		if a.Size.Y != b.Size.Y {
			t.Errorf("at %gx the password field is %d tall, the plain one %d",
				scale, b.Size.Y, a.Size.Y)
		}
	}
}

// Reopening the editor must not show a password that was revealed last time.
func TestReopeningTheProxyEditorHidesThePasswordAgain(t *testing.T) {
	a := newTestApp(t)
	p := config.Proxy{ID: "p1", Label: "SSH", Type: config.ProxySOCKS5, Host: "127.0.0.1", Port: 1080, Password: "hunter2"}

	m := newProxyModal(a, p, 0)
	if m.pass.Mask != secretMask {
		t.Fatal("the editor opened with the password showing")
	}
	m.pass.Mask = 0 // as if the eye had been clicked

	again := newProxyModal(a, p, 0)
	if again.pass.Mask != secretMask {
		t.Error("the password was still showing when the editor was opened again")
	}
}
