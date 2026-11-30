package ui

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/theme"
)

// The step colours stay within half a step of colorscale's own colour
// for the same value, for ordinary, tied and equal anchors and values
// beyond the ends: the cells show the canonical gradient.
func TestHeatStepMatchesGradient(t *testing.T) {
	stops := heatStops(nil, false)
	colors := heatColors(stops)
	rng := rand.New(rand.NewPCG(1, 2))

	// Half a step of the widest stop-to-stop channel change, plus rounding.
	tol := 0.5/float64((heatSteps-1)/2) + 1e-9

	for _, a := range []colorscale.Anchors{
		{0, 50, 100}, {-10, 0, 1000}, {0, 0, 10}, {0, 10, 10}, {5, 5, 5}, {100, 50, 0},
	} {
		g := colorscale.New(a, stops)

		for range 2000 {
			v := -20 + rng.Float64()*1100
			want, ok := g.At(v)
			k, kok := heatStep(a, v)

			if ok != kok {
				t.Fatalf("anchors %v, v %v: ok %v, step ok %v", a, v, ok, kok)
			}

			if d := channelDist(colors[k], want); d > tol {
				t.Fatalf("anchors %v, v %v: step %d is %v off the gradient's %+v", a, v, k, d, want)
			}
		}

		// The anchors themselves, as At sees them.
		for _, v := range a {
			want, _ := g.At(v)
			k, _ := heatStep(a, v)

			if d := channelDist(colors[k], want); d > 1e-9 {
				t.Fatalf("anchors %v at %v: step %d is %v off", a, v, k, d)
			}
		}
	}

	for _, v := range []float64{math.NaN(), math.Inf(1)} {
		if _, ok := heatStep(colorscale.Anchors{0, 1, 2}, v); ok {
			t.Errorf("step for %v", v)
		}
	}

	if _, ok := heatStep(colorscale.Anchors{0, math.NaN(), 2}, 1); ok {
		t.Error("step with an anchor that is not finite")
	}
}

func channelDist(a, b colorscale.RGB) float64 {
	return max(math.Abs(a.R-b.R), math.Abs(a.G-b.G), math.Abs(a.B-b.B))
}

// The stops come from the theme's palette for the appearance; one that
// does not parse falls back to the built-in stop.
func TestHeatStops(t *testing.T) {
	def := theme.Default()

	for _, dark := range []bool{false, true} {
		got := heatStops(def, dark)
		sc := def.Palette(dark).Scale

		for i, hex := range []string{sc.Low, sc.Mid, sc.High} {
			c, _ := theme.ParseColor(hex)
			if got[i] != (colorscale.RGB{R: c.R, G: c.G, B: c.B}) {
				t.Fatalf("dark %v stop %d = %+v, want %s", dark, i, got[i], hex)
			}
		}
	}

	if heatStops(def, false) == heatStops(def, true) {
		t.Fatal("light and dark stops are the same")
	}

	custom := *def
	custom.Light.Scale = theme.ScaleColors{Low: "#000000", Mid: "not a colour", High: "#ffffff"}
	got := heatStops(&custom, false)
	want := heatStops(def, false)

	if got[0] != (colorscale.RGB{}) || got[1] != want[1] || got[2] != (colorscale.RGB{R: 1, G: 1, B: 1}) {
		t.Fatalf("custom stops %+v", got)
	}
}

func TestHeatMode(t *testing.T) {
	if heatMode(chartdata.GradientMinAvgMax) != colorscale.MinAvgMax || heatMode(chartdata.GradientPercentiles) != colorscale.Percentiles {
		t.Fatal("heat colours map to the wrong modes")
	}
}
