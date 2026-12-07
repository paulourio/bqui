package colorscale

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// hexRGB is the colour 0xRRGGBB.
func hexRGB(h uint32) RGB {
	return RGB{float64(h>>16&0xFF) / 255, float64(h>>8&0xFF) / 255, float64(h&0xFF) / 255}
}

// Gradient maps values to the colours of three stops (low, middle, high;
// green, yellow and red in bqui's themes).
type Gradient struct {
	a     Anchors
	stops [3]RGB
	ok    bool // all anchors finite
}

// New is the gradient over a with the low, middle and high colours of
// stops, used as given (the caller owns their contrast against its text;
// Contrast measures it). Anchors out of order are sorted.
func New(a Anchors, stops [3]RGB) Gradient {
	g := Gradient{a: a, stops: stops, ok: true}
	slices.Sort(g.a[:])

	for _, v := range g.a {
		g.ok = g.ok && !math.IsNaN(v) && !math.IsInf(v, 0)
	}

	return g
}

// At is v's colour: interpolated in sRGB between neighbouring anchors,
// the end colours beyond the ends, the middle colour when all anchors are
// equal. A value at the low anchor is the low colour even when the
// middle anchor equals it (say p10 = p50 = 0 in a mostly zero column), so
// colours jump from green to yellow just above it. ok is false for NaN
// and ±Inf, and when an anchor is not finite (leave the cell uncoloured).
// O(1).
func (g Gradient) At(v float64) (c RGB, ok bool) {
	if !g.ok || math.IsNaN(v) || math.IsInf(v, 0) {
		return RGB{}, false
	}

	lo, mid, hi := g.a[0], g.a[1], g.a[2]

	switch {
	case lo == hi:
		return g.stops[1], true
	case v <= lo:
		return g.stops[0], true
	case v >= hi:
		return g.stops[2], true
	case v < mid:
		return Mix(g.stops[0], g.stops[1], frac(lo, mid, v)), true
	default:
		return Mix(g.stops[1], g.stops[2], frac(mid, hi, v)), true
	}
}

// frac is where v sits in [a, b] (a < b, v inside), as a fraction;
// halves keep the differences from overflowing. When the halves of
// subnormal a, b and v round together, 0/0 is NaN, which min and max
// would pass through: it reads as 0.
func frac(a, b, v float64) float64 {
	f := (v/2 - a/2) / (b/2 - a/2)
	if !(f >= 0) {
		return 0
	}

	return min(f, 1)
}

// Stops are the colours at the three anchors (legend swatches).
func (g Gradient) Stops() [3]RGB { return g.stops }

// Legend is "p10 = 12 · p50 = 48 · p90 = 310" (or min/avg/max), each
// anchor formatted by format; a nil format prints the shortest decimal.
// A formatted anchor that starts with "≈" (an approximation) takes that
// sign in place of "=": "avg ≈ 541.7", not "avg = ≈541.7".
func Legend(m Mode, a Anchors, format func(float64) string) string {
	parts := LegendLabels(m, a, format)
	return strings.Join(parts[:], " · ")
}

// LegendLabels pairs each colour stop with its formatted anchor.
func LegendLabels(m Mode, a Anchors, format func(float64) string) [3]string {
	if format == nil {
		format = func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	}

	names := m.AnchorNames()
	var parts [3]string

	for i, n := range names {
		v, sign := format(a[i]), " = "
		if rest, ok := strings.CutPrefix(v, "≈"); ok {
			v, sign = strings.TrimLeft(rest, " "), " ≈ "
		}

		parts[i] = n + sign + v
	}

	return parts
}
