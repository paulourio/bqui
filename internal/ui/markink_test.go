package ui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/colorscale"
)

func hexRGB(s string) colorscale.RGB {
	v, _ := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 32)

	return colorscale.RGB{R: float64(v>>16&0xff) / 255, G: float64(v>>8&0xff) / 255, B: float64(v&0xff) / 255}
}

// TestMarkInkContrast checks the review's cases: function colours of
// light and dark themes and every chip text colour, on the call mark
// over each appearance's background, reach WCAG AA (they did not before
// markInk: #795e26 was 3.81:1 on the light mark).
func TestMarkInkContrast(t *testing.T) {
	t.Parallel()

	cases := []struct {
		dark   bool
		accent colorscale.RGB
		funcs  []string
	}{
		{false, colorscale.RGB{R: 0, G: 122.0 / 255, B: 1}, []string{"#795e26", "#7a5a12", "#5e2cbc", "#82aaff"}},
		{true, colorscale.RGB{R: 10.0 / 255, G: 132.0 / 255, B: 1}, []string{"#dcdcaa", "#e0c48a", "#82aaff"}},
	}
	for _, c := range cases {
		base := fallbackGraphPalette(c.dark).Base

		texts := make([]colorscale.RGB, 0, len(c.funcs)+varHues)
		for _, f := range c.funcs {
			texts = append(texts, hexRGB(f))
		}

		for k := range varHues {
			fg, _ := varInk(base, c.dark, k, false)
			texts = append(texts, fg)
		}

		for i, tx := range texts {
			fg, bg := markInk(base, c.accent, tx)
			if r := colorscale.Contrast(fg, 1, bg); r < colorscale.MaxTextContrast-1e-6 {
				t.Errorf("dark %v text %d: %.2f:1 on the mark", c.dark, i, r)
			}

			if bg == base {
				t.Errorf("dark %v: the mark equals the background", c.dark)
			}
		}
	}

	// Control: the light theme's function colour on the mark as drawn
	// before (unadjusted) misses AA.
	_, bg := markInk(colorscale.RGB{R: 1, G: 1, B: 1}, colorscale.RGB{G: 122.0 / 255, B: 1}, hexRGB("#795e26"))
	if colorscale.Contrast(hexRGB("#795e26"), 1, bg) >= colorscale.MaxTextContrast {
		t.Error("control: the unadjusted colour already passes")
	}
}
