package colstyle

import (
	"math"
	"testing"

	"github.com/paulourio/bqui/internal/colorscale"
)

var testStops = [3]colorscale.RGB{{R: 0.35, G: 0.63, B: 0.31}, {R: 0.93, G: 0.79, B: 0.28}, {R: 0.88, G: 0.34, B: 0.35}}

// TestShadeFollowsGradient: the shade of every value is within one step
// of colorscale's own colour for it, and the ends and middle are exact.
func TestShadeFollowsGradient(t *testing.T) {
	a := colorscale.Anchors{10, 40, 100}
	g := colorscale.New(a, testStops)
	shades := Shades(testStops)

	for v := -5.0; v <= 110; v += 0.25 {
		step, ok := Shade(a, v)
		want, wok := g.At(v)

		if !ok || !wok {
			t.Fatalf("%v: shade %v, gradient %v", v, ok, wok)
		}

		got := shades[step]
		if d := math.Max(math.Abs(got.R-want.R), math.Max(math.Abs(got.G-want.G), math.Abs(got.B-want.B))); d > 1.0/62+1e-9 {
			t.Fatalf("%v: step %d = %+v, gradient %+v (off by %v)", v, step, got, want, d)
		}
	}

	for _, c := range []struct {
		v    float64
		step int
	}{{-1, 0}, {10, 0}, {40, 32}, {100, 63}, {1e9, 63}} {
		if step, _ := Shade(a, c.v); step != c.step {
			t.Errorf("Shade(%v) = %d, want %d", c.v, step, c.step)
		}
	}

	if shades[0] != testStops[0] || shades[31] != testStops[1] || shades[32] != testStops[1] || shades[63] != testStops[2] {
		t.Error("shades do not end on the stops")
	}

	if step, ok := Shade(colorscale.Anchors{5, 5, 5}, 5); !ok || shades[step] != testStops[1] {
		t.Errorf("equal anchors: step %d", step)
	}

	for _, bad := range []float64{math.NaN(), math.Inf(1)} {
		if _, ok := Shade(a, bad); ok {
			t.Errorf("%v shaded", bad)
		}

		if _, ok := Shade(colorscale.Anchors{0, bad, 1}, 0.5); ok {
			t.Errorf("anchor %v shaded", bad)
		}
	}
}

func TestBackgroundMenuFacts(t *testing.T) {
	if BackgroundTitle(BackgroundNone) != "None" || BackgroundTitle(BackgroundPercentiles) != "Gradient Percentiles (10-50-90)" {
		t.Error("titles")
	}

	if !BackgroundEnabled("NUMERIC") || BackgroundEnabled("STRING") || BackgroundEnabled("TIMESTAMP") {
		t.Error("enabled types")
	}

	if m, ok := (Background{Kind: BackgroundMinAvgMax}).Mode(); !ok || m != colorscale.MinAvgMax {
		t.Error("mode")
	}
}
