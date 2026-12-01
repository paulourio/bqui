package colstyle

import (
	"math"
	"slices"

	"github.com/paulourio/bqui/internal/colorscale"
)

// ShadeSteps is how many colours a background scale is drawn with: each
// half of the gradient (low to middle, middle to high) in 32 steps, so a
// grid needs at most 64 colours per set of stops, whatever the values.
const ShadeSteps = 64

const halfSteps = ShadeSteps / 2

// Mode is the colorscale mode of a background kind (ok false for none).
func (b Background) Mode() (m colorscale.Mode, ok bool) {
	switch b.Kind {
	case BackgroundPercentiles:
		return colorscale.Percentiles, true
	case BackgroundMinAvgMax:
		return colorscale.MinAvgMax, true
	default:
		return 0, false
	}
}

// BackgroundTitle is the menu title of a background kind.
func BackgroundTitle(k BackgroundKind) string {
	m, ok := Background{Kind: k}.Mode()
	if !ok {
		return "None"
	}

	return m.Title()
}

// Backgrounds lists the background kinds in menu order.
var Backgrounds = []BackgroundKind{BackgroundNone, BackgroundPercentiles, BackgroundMinAvgMax}

// BackgroundEnabled reports whether a column of type typ can be coloured
// by value: the numeric types.
func BackgroundEnabled(typ string) bool { return slices.Contains(numeric, typ) }

// Shade is the step, 0 to ShadeSteps-1, of v on a scale with anchors a,
// following colorscale.Gradient.At: the low step at or below the low
// anchor, the high one at or above the high anchor, the middle colour
// when all anchors are equal. ok is false for NaN, ±Inf and non-finite
// anchors (no colour).
func Shade(a colorscale.Anchors, v float64) (step int, ok bool) {
	slices.Sort(a[:])

	for _, x := range append(a[:], v) {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
	}

	lo, mid, hi := a[0], a[1], a[2]

	switch {
	case lo == hi:
		return halfSteps - 1, true
	case v <= lo:
		return 0, true
	case v >= hi:
		return ShadeSteps - 1, true
	case v < mid:
		return int(math.Round(frac(lo, mid, v) * (halfSteps - 1))), true
	default:
		return halfSteps + int(math.Round(frac(mid, hi, v)*(halfSteps-1))), true
	}
}

// frac is where v sits in [a, b], as colorscale computes it.
func frac(a, b, v float64) float64 {
	f := (v/2 - a/2) / (b/2 - a/2)
	if !(f >= 0) {
		return 0
	}

	return min(f, 1)
}

// Shades are the colours of the ShadeSteps steps for stops: the first
// half runs from the low to the middle stop, the second from the middle
// to the high one, each including its ends.
func Shades(stops [3]colorscale.RGB) [ShadeSteps]colorscale.RGB {
	var out [ShadeSteps]colorscale.RGB

	for i := range halfSteps {
		f := float64(i) / (halfSteps - 1)
		out[i] = mix(stops[0], stops[1], f)
		out[halfSteps+i] = mix(stops[1], stops[2], f)
	}

	return out
}

func mix(a, b colorscale.RGB, f float64) colorscale.RGB {
	return colorscale.RGB{R: a.R + f*(b.R-a.R), G: a.G + f*(b.G-a.G), B: a.B + f*(b.B-a.B)}
}
