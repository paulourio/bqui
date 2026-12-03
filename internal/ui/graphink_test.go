package ui

import (
	"fmt"
	"testing"

	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/theme"
)

// graphShares are the heat levels the ink tests walk: 0, 0.05, …, 1.
func graphShares() []float64 {
	out := make([]float64, 0, 21)
	for i := range 21 {
		out = append(out, float64(i)/20)
	}

	return out
}

// checkGraphInks asserts every text of every heat level reaches its
// minimum contrast on the node's fill.
func checkGraphInks(t *testing.T, name string, p graphPalette) {
	t.Helper()

	idle := colorscale.Contrast(p.Secondary, p.SecondaryA, p.Base)

	for _, share := range graphShares() {
		in := p.node(share)
		checks := []struct {
			text string
			ink  colorscale.RGB
			min  float64
		}{
			{"flag", in.Flag, graphTextContrast},
			{"title", in.Title, graphTextContrast},
			{"detail", in.Detail, min(graphTextContrast, idle)},
		}

		for _, c := range checks {
			if got := colorscale.Contrast(c.ink, 1, in.Fill); got < c.min-1e-9 {
				t.Errorf("%s share %.2f: %s contrast %.3f < %.3f", name, share, c.text, got, c.min)
			}
		}
	}
}

func hexColor(t *testing.T, s string) (colorscale.RGB, float64) {
	t.Helper()

	c, err := theme.ParseColor(s)
	if err != nil {
		t.Fatalf("color %q: %v", s, err)
	}

	return colorscale.RGB{R: c.R, G: c.G, B: c.B}, c.A
}

// TestGraphInksThemes checks the built-in themes' hot colours on the
// macOS colours of each appearance.
func TestGraphInksThemes(t *testing.T) {
	t.Parallel()

	for _, th := range theme.Builtins() {
		for _, look := range []struct {
			name string
			pal  theme.Palette
			dark bool
		}{{"light", th.Light, false}, {"dark", th.Dark, true}} {
			p := fallbackGraphPalette(look.dark)
			if look.pal.Plan.Hot != "" {
				p.Hot, p.HotA = hexColor(t, look.pal.Plan.Hot)
			}

			checkGraphInks(t, th.Name+" "+look.name, p)
		}
	}
}

// TestGraphInksAdversarial checks custom hot colours chosen to break
// the inks: the background's own colour, a fill near luminance 0.18
// where only near-black or near-white reaches 4.5:1, and translucency.
func TestGraphInksAdversarial(t *testing.T) {
	t.Parallel()

	for _, dark := range []bool{false, true} {
		for _, hot := range []string{"#000000", "#ffffff", "#777777", "#f2732680", "#1e1e1e", "#00000000"} {
			p := fallbackGraphPalette(dark)
			p.Hot, p.HotA = hexColor(t, hot)
			checkGraphInks(t, fmt.Sprintf("hot %s dark=%v", hot, dark), p)
		}

		p := fallbackGraphPalette(dark)
		p.Hot = p.Base
		checkGraphInks(t, fmt.Sprintf("hot = base dark=%v", dark), p)
	}
}

// TestGraphInksControl checks that the fixture shows the defect: the raw
// hot colour on the busiest node's fill is below the minimum.
func TestGraphInksControl(t *testing.T) {
	t.Parallel()

	for _, dark := range []bool{false, true} {
		p := fallbackGraphPalette(dark)
		in := p.node(1)

		if c := colorscale.Contrast(p.Hot, 1, in.Fill); c >= graphTextContrast {
			t.Errorf("dark=%v: raw hot on the hottest fill reads %.2f; the fixture no longer shows the defect", dark, c)
		}

		if in.Flag == p.Hot {
			t.Errorf("dark=%v: the flag kept the raw hot colour", dark)
		}
	}
}

// TestGraphInksIdle checks that an idle node keeps the wanted colours
// where they already read: the fill is the base and the detail is the
// secondary label colour as macOS draws it.
func TestGraphInksIdle(t *testing.T) {
	t.Parallel()

	for _, dark := range []bool{false, true} {
		p := fallbackGraphPalette(dark)
		in := p.node(0)

		if in.Fill != p.Base {
			t.Errorf("dark=%v: idle fill %v, want base %v", dark, in.Fill, p.Base)
		}

		if want := colorscale.Over(p.Secondary, p.SecondaryA, p.Base); in.Detail != want {
			t.Errorf("dark=%v: idle detail %v, want %v", dark, in.Detail, want)
		}
	}

	if slotShare(5, 0) != 0 || slotShare(5, 10) != 0.5 {
		t.Error("slotShare")
	}
}
