package colorscale

import (
	"math"
	"strconv"
	"testing"
)

var (
	black = RGB{0, 0, 0}
	white = RGB{1, 1, 1}

	// testStops are arbitrary distinct stops; the gradient uses them as given.
	testStops = [3]RGB{hexRGB(0x59A14F), hexRGB(0xEDC948), hexRGB(0xE15759)}
)

func TestGradientStops(t *testing.T) {
	t.Parallel()

	g := New(Anchors{10, 20, 40}, testStops)
	st := g.Stops()

	if st != testStops {
		t.Fatalf("Stops() = %v, want the stops given to New", st)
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
		{15, Mix(st[0], st[1], 0.5)},
		{30, Mix(st[1], st[2], 0.5)},
	}

	for _, c := range cases {
		if got, ok := g.At(c.v); !ok || !near(got, c.want) {
			t.Errorf("At(%v) = %v, %v; want %v", c.v, got, ok, c.want)
		}
	}

	mid := RGB{(st[0].R + st[1].R) / 2, (st[0].G + st[1].G) / 2, (st[0].B + st[1].B) / 2}
	if got, _ := g.At(15); !near(got, mid) {
		t.Errorf("midpoint %v, want the sRGB mean %v", got, mid)
	}

	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, ok := g.At(v); ok {
			t.Errorf("At(%v) ok", v)
		}
	}
}

func near(a, b RGB) bool {
	return math.Abs(a.R-b.R) < 1e-12 && math.Abs(a.G-b.G) < 1e-12 && math.Abs(a.B-b.B) < 1e-12
}

func TestGradientDegenerate(t *testing.T) {
	t.Parallel()

	g := New(Anchors{5, 5, 5}, testStops)
	st := g.Stops()

	for _, v := range []float64{-1, 5, 7} {
		if got, ok := g.At(v); !ok || got != st[1] {
			t.Errorf("equal anchors At(%v) = %v, want the middle colour", v, got)
		}
	}

	g = New(Anchors{5, 5, 9}, testStops)
	if got, _ := g.At(5); got != st[0] {
		t.Errorf("low = mid: At(low) = %v, want the low colour", got)
	}

	if got, _ := g.At(7); !near(got, Mix(st[1], st[2], 0.5)) {
		t.Errorf("low = mid: At(7) = %v, want halfway from middle to high", got)
	}

	// Out of order anchors are sorted.
	if got, _ := New(Anchors{40, 10, 20}, testStops).At(10); got != st[0] {
		t.Errorf("unsorted anchors: At(10) = %v, want the low colour", got)
	}

	// Anchors at the ends of float64: the fraction does not overflow.
	g = New(Anchors{-math.MaxFloat64, 0, math.MaxFloat64}, testStops)
	if got, ok := g.At(-math.MaxFloat64 / 2); !ok || !near(got, Mix(g.Stops()[0], g.Stops()[1], 0.5)) {
		t.Errorf("huge anchors: At = %v, %v", got, ok)
	}

	// Subnormal anchors whose halves round together give a defined colour.
	ulp := math.SmallestNonzeroFloat64
	if got, ok := New(Anchors{3 * ulp, 5 * ulp, 1}, testStops).At(4 * ulp); !ok || math.IsNaN(got.R) || math.IsNaN(got.G) || math.IsNaN(got.B) {
		t.Errorf("subnormal anchors: At = %v, %v", got, ok)
	}

	if _, ok := New(Anchors{math.NaN(), 1, 2}, testStops).At(1); ok {
		t.Error("a NaN anchor colours values")
	}
}

// TestContrast checks the WCAG ratio and the alpha composite.
func TestContrast(t *testing.T) {
	t.Parallel()

	cases := []struct {
		fg    RGB
		alpha float64
		bg    RGB
		want  float64
	}{
		{black, 1, white, 21},
		{white, 1, black, 21},
		{white, 1, white, 1},
		{white, 0, black, 1},  // fully transparent text is the background
		{white, 2, black, 21}, // alpha clamped
		{white, math.NaN(), black, 21},
		{hexRGB(0x777777), 1, white, 4.478},    // the classic just-under-AA grey
		{white, 0.85, hexRGB(0xE15759), 3.069}, // 3.678 opaque
	}

	for _, c := range cases {
		if got := Contrast(c.fg, c.alpha, c.bg); math.Abs(got-c.want) > 0.001 {
			t.Errorf("Contrast(%v, %v, %v) = %.4f, want %.3f", c.fg, c.alpha, c.bg, got, c.want)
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

	// An approximate anchor ("≈541.7", or "≈ 541.7") takes "≈" as its
	// sign; exact anchors keep "=".
	approx := func(v float64) string {
		if v == 541.66 {
			return "≈541.7"
		}

		if v == 9e9 {
			return "≈ 9B"
		}

		return strconv.FormatFloat(v, 'g', -1, 64)
	}

	if got, want := Legend(MinAvgMax, Anchors{3, 541.66, 9e9}, approx), "min = 3 · avg ≈ 541.7 · max ≈ 9B"; got != want {
		t.Errorf("Legend = %q, want %q", got, want)
	}

	if got, want := Legend(Percentiles, Anchors{541.66, 600, 700}, approx), "p10 ≈ 541.7 · p50 = 600 · p90 = 700"; got != want {
		t.Errorf("Legend = %q, want %q", got, want)
	}
}
