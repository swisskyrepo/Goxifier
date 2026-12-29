package ui

import (
	"image"
	"testing"
)

// Every entry has to be keyed by a real alpha-2 code and have something to
// draw, because a lookup answers with a code and nothing else validates it.
func TestFlagTableIsWellFormed(t *testing.T) {
	for code, spec := range flags {
		if len(code) != 2 || code != upper(code) {
			t.Errorf("%q is not an upper-case alpha-2 code", code)
		}
		if len(spec.bands) == 0 {
			t.Errorf("%s has no field to draw", code)
		}
		for i, b := range spec.bands {
			if b.col.A == 0 {
				t.Errorf("%s band %d is transparent", code, i)
			}
			if b.weight < 0 {
				t.Errorf("%s band %d has a negative weight", code, i)
			}
		}
	}
}

// The box is the same size whether the flag is drawn, replaced by a chip, or
// left empty, so that the address beside it does not move when a check lands.
func TestFlagBoxKeepsItsSize(t *testing.T) {
	th := NewTheme()
	want := image.Pt(flagSize.X, flagSize.Y)
	for _, code := range []string{"FR", "US", "GB", "ZA", "XX", ""} {
		gtx := exactGtx(200, 40)
		gtx.Constraints.Min = image.Point{}
		got := th.flagBox(code)(gtx).Size
		if got != want {
			t.Errorf("flagBox(%q) = %v, want %v", code, got, want)
		}
	}
}

// Drawing must not panic for any entry, whatever devices it carries.
func TestEveryFlagDraws(t *testing.T) {
	th := NewTheme()
	for code := range flags {
		gtx := exactGtx(200, 40)
		gtx.Constraints.Min = image.Point{}
		th.flagBox(code)(gtx)
	}
}
