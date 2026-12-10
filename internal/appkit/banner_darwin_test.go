//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestBannerColorsFollowAppearance checks that a shown note's fill and an
// error's border take the window's appearance each time it changes: the
// note's 5% fill once stayed dark mode's white after a switch to light
// mode, where it could not be seen.
func TestBannerColorsFollowAppearance(t *testing.T) {
	var win objc.ID

	b := (*Banner)(nil)

	onMain(t, func() {
		win = NewWindow("banner", MakeRect(0, 0, 500, 200))
		b = NewBanner()
		objc.Msg(objc.Msg(win, "contentView"), "addSubview:", b.View)
	})
	defer onMain(t, func() { objc.Msg(win, "close") })

	// fill is the sRGB red, green, blue and alpha of the box's fill.
	fill := func() (r, g, bl, a float64) {
		c := objc.Msg(objc.Msg(b.View, "fillColor"), "colorUsingColorSpace:", objc.Msg(objc.Cls("NSColorSpace"), "sRGBColorSpace"))

		return objc.Send[float64](c, "redComponent"), objc.Send[float64](c, "greenComponent"),
			objc.Send[float64](c, "blueComponent"), objc.Send[float64](c, "alphaComponent")
	}

	look := func(name string) {
		objc.Msg(win, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(name)))
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")
	}

	onMain(t, func() { b.ShowNote("Note", "detail", "") })

	for _, step := range []struct {
		look  string
		light bool // the fill is dark (on a light window)
	}{
		{"NSAppearanceNameDarkAqua", false},
		{"NSAppearanceNameAqua", true},
		{"NSAppearanceNameDarkAqua", false},
	} {
		onMain(t, func() {
			look(step.look)

			r, g, bl, a := fill()
			dark := r+g+bl < 1.5
			if dark != step.light || a < 0.04 || a > 0.06 {
				t.Errorf("%s: note fill rgb(%.2f, %.2f, %.2f) alpha %.2f, want a %s fill at 5%%",
					step.look, r, g, bl, a, map[bool]string{true: "dark", false: "light"}[step.light])
			}
		})
	}

	// An error shown in dark mode keeps a red fill after the switch.
	onMain(t, func() {
		b.Show("Error", "detail", "")
		look("NSAppearanceNameAqua")

		if r, g, _, a := fill(); r < g || a < 0.07 || a > 0.09 {
			t.Errorf("error fill in light mode: red %.2f green %.2f alpha %.2f, want red at 8%%", r, g, a)
		}

		if w := objc.Send[float64](b.View, "borderWidth"); w != 1 {
			t.Errorf("error border %.1f pt, want 1", w)
		}
	})
}
