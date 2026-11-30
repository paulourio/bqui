package colorscale

import (
	"math"
	"strconv"
	"testing"
)

// luminance is the WCAG relative luminance of c.
func luminance(c RGB) float64 {
	lin := func(v float64) float64 {
		if v <= 0.04045 {
			return v / 12.92
		}

		return math.Pow((v+0.055)/1.055, 2.4)
	}

	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// contrast is the WCAG contrast ratio of a and b.
func contrast(a, b RGB) float64 {
	la, lb := luminance(a), luminance(b)

	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

var (
	black = RGB{0, 0, 0}
	white = RGB{1, 1, 1}
)

func TestGradientStops(t *testing.T) {
	t.Parallel()

	a := Anchors{10, 20, 40}
	for _, th := range []Theme{Light, Dark} {
		g := New(a, th)
		st := g.Stops()

		for i, want := range gradientStops[th] {
			if st[i] != hexRGB(want) {
				t.Errorf("theme %d stop %d = %v, want #%06X", th, i, st[i], want)
			}
		}

		cases := []struct {
			v    float64
			want RGB
		}{
			{10, st[0]},
			{20, st[1]},
			{40, st[2]},
			{-1e308, st[0]},
			{9.999, st[0]},
			{40.001, st[2]},
			{math.MaxFloat64, st[2]},
			{15, mix(st[0], st[1], 0.5)},
			{30, mix(st[1], st[2], 0.5)},
		}

		for _, c := range cases {
			if got, ok := g.At(c.v); !ok || !near(got, c.want) {
				t.Errorf("theme %d At(%v) = %v, %v; want %v", th, c.v, got, ok, c.want)
			}
		}

		mid := RGB{(st[0].R + st[1].R) / 2, (st[0].G + st[1].G) / 2, (st[0].B + st[1].B) / 2}
		if got, _ := g.At(15); !near(got, mid) {
			t.Errorf("theme %d midpoint %v, want the sRGB mean %v", th, got, mid)
		}

		for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
			if _, ok := g.At(v); ok {
				t.Errorf("At(%v) ok", v)
			}
		}
	}
}

func near(a, b RGB) bool {
	return math.Abs(a.R-b.R) < 1e-12 && math.Abs(a.G-b.G) < 1e-12 && math.Abs(a.B-b.B) < 1e-12
}

func TestGradientDegenerate(t *testing.T) {
	t.Parallel()

	g := New(Anchors{5, 5, 5}, Light)
	st := g.Stops()

	for _, v := range []float64{-1, 5, 7} {
		if got, ok := g.At(v); !ok || got != st[1] {
			t.Errorf("equal anchors At(%v) = %v, want the middle colour", v, got)
		}
	}

	g = New(Anchors{5, 5, 9}, Light)
	if got, _ := g.At(5); got != st[0] {
		t.Errorf("low = mid: At(low) = %v, want the low colour", got)
	}

	if got, _ := g.At(7); !near(got, mix(st[1], st[2], 0.5)) {
		t.Errorf("low = mid: At(7) = %v, want halfway from middle to high", got)
	}

	// Out of order anchors are sorted.
	if got, _ := New(Anchors{40, 10, 20}, Light).At(10); got != st[0] {
		t.Errorf("unsorted anchors: At(10) = %v, want the low colour", got)
	}

	// Anchors at the ends of float64: the fraction does not overflow.
	g = New(Anchors{-math.MaxFloat64, 0, math.MaxFloat64}, Dark)
	if got, ok := g.At(-math.MaxFloat64 / 2); !ok || !near(got, mix(g.Stops()[0], g.Stops()[1], 0.5)) {
		t.Errorf("huge anchors: At = %v, %v", got, ok)
	}

	// Subnormal anchors whose halves round together give a defined colour.
	ulp := math.SmallestNonzeroFloat64
	if got, ok := New(Anchors{3 * ulp, 5 * ulp, 1}, Light).At(4 * ulp); !ok || math.IsNaN(got.R) || math.IsNaN(got.G) || math.IsNaN(got.B) {
		t.Errorf("subnormal anchors: At = %v, %v", got, ok)
	}

	if _, ok := New(Anchors{math.NaN(), 1, 2}, Light).At(1); ok {
		t.Error("a NaN anchor colours values")
	}
}

// labelAlpha is the opacity of the system label colour cell text is
// drawn in (NSColor.labelColor: black or white at about 85 %).
const labelAlpha = 0.85

// over is text colour fg at opacity alpha composited over bg.
func over(fg RGB, alpha float64, bg RGB) RGB {
	return mix(bg, fg, alpha)
}

// TestGradientContrast: the theme's label colour (black on Light, white
// on Dark, at 85 % opacity over the cell) reads at ≥ 4.5:1 (WCAG AA) on
// every stop and on the colours a quarter, half and three quarters
// between neighbouring stops.
func TestGradientContrast(t *testing.T) {
	t.Parallel()

	// Controls: the check rejects white text on the light yellow, and
	// translucent white on the former dark green, which passed only for
	// opaque white.
	if c := contrast(white, hexRGB(gradientStops[Light][1])); c >= 4.5 {
		t.Fatalf("control: white on light yellow = %.2f, want < 4.5", c)
	}

	if old := hexRGB(0x2E7D50); contrast(over(white, labelAlpha, old), old) >= 4.5 || contrast(white, old) < 4.5 {
		t.Fatalf("control: #2E7D50 should pass only for opaque white")
	}

	text := map[Theme]RGB{Light: black, Dark: white}
	for th, fg := range text {
		g := New(Anchors{0, 4, 8}, th)
		for v := 0.0; v <= 8; v++ {
			c, _ := g.At(v)
			if r := contrast(over(fg, labelAlpha, c), c); r < 4.5 {
				t.Errorf("theme %d at %v/8: contrast %.2f < 4.5 for %v", th, v, r, c)
			}
		}
	}
}

func TestLegend(t *testing.T) {
	t.Parallel()

	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }

	if got, want := Legend(Percentiles, Anchors{12, 48, 310}, f), "p10 = 12 · p50 = 48 · p90 = 310"; got != want {
		t.Errorf("Legend = %q, want %q", got, want)
	}

	if got, want := Legend(MinAvgMax, Anchors{-1, 0.5, 2}, nil), "min = -1 · avg = 0.5 · max = 2"; got != want {
		t.Errorf("Legend = %q, want %q", got, want)
	}
}
