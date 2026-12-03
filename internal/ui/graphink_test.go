package ui

import (
	"fmt"
	"math"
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

// TestGraphInkCache checks that the cache gives what node computes,
// computes each stage once per palette, starts over when the palette
// changes or on reset, and that fill is node's fill.
func TestGraphInkCache(t *testing.T) {
	t.Parallel()

	light, dark := fallbackGraphPalette(false), fallbackGraphPalette(true)

	var c graphInks

	for round := range 3 {
		for id, share := range graphShares() {
			if got, want := c.node(light, int64(id), share), light.node(share); got != want {
				t.Fatalf("round %d stage %d: %+v, want %+v", round, id, got, want)
			}
		}
	}

	n := len(graphShares())
	if c.misses != n {
		t.Errorf("%d stages over 3 draws computed %d times, want %d", n, c.misses, n)
	}

	if got, want := c.node(dark, 0, 1), dark.node(1); got != want || c.misses != n+1 {
		t.Errorf("after an appearance change: %+v (misses %d), want %+v computed again", got, c.misses, want)
	}

	c.reset()

	if c.node(dark, 0, 0); c.misses != n+2 {
		t.Errorf("after reset: misses %d, want %d", c.misses, n+2)
	}

	for _, share := range append(graphShares(), -1, 2, math.NaN()) {
		if light.fill(share) != light.node(share).Fill {
			t.Errorf("fill(%v) differs from node's", share)
		}
	}
}

// graphBenchStages is a large plan's stage count for the benchmarks.
const graphBenchStages = 1000

// BenchmarkNodeInks is one uncached draw's ink work over a large plan
// (Paper dark, the most search steps). A record for pinned runs, not a
// speed claim.
func BenchmarkNodeInks(b *testing.B) {
	p := benchPalette(b)

	for b.Loop() {
		for i := range graphBenchStages {
			_ = p.node(float64(i) / graphBenchStages)
		}
	}
}

// BenchmarkNodeInksCached is a redraw's ink work once the cache holds
// every stage.
func BenchmarkNodeInksCached(b *testing.B) {
	p := benchPalette(b)

	var c graphInks

	for b.Loop() {
		for i := range graphBenchStages {
			_ = c.node(p, int64(i), float64(i)/graphBenchStages)
		}
	}
}

// BenchmarkNodeFill is the minimap's per-draw work.
func BenchmarkNodeFill(b *testing.B) {
	p := benchPalette(b)

	for b.Loop() {
		for i := range graphBenchStages {
			_ = p.fill(float64(i) / graphBenchStages)
		}
	}
}

func benchPalette(b *testing.B) graphPalette {
	b.Helper()

	p := fallbackGraphPalette(true)

	c, err := theme.ParseColor("#e0864f") // Paper dark
	if err != nil {
		b.Fatal(err)
	}

	p.Hot = colorscale.RGB{R: c.R, G: c.G, B: c.B}

	return p
}
