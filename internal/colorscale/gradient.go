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

// gradientStops are the low (green), middle (yellow) and high (red)
// colours per theme, as 0xRRGGBB. Light is the spreadsheet standard, read
// with black text; Dark is read with white text. Tests enforce 4.5:1 for
// the system label colour (that text at 85 % opacity) on these stops and
// on the colours between them.
var gradientStops = [...][3]uint32{
	Light: {0x63BE7B, 0xFFEB84, 0xF8696B},
	Dark:  {0x2B764B, 0x76671C, 0x8B3030},
}

// Gradient maps values to the green–yellow–red colours of a theme.
type Gradient struct {
	a     Anchors
	stops [3]RGB
	ok    bool // all anchors finite
}

// New is the gradient over a for theme t; anchors out of order are
// sorted. Light stops: #63BE7B, #FFEB84, #F8696B; Dark stops: #2B764B,
// #76671C, #8B3030.
func New(a Anchors, t Theme) Gradient {
	if t != Dark {
		t = Light
	}

	g := Gradient{a: a, ok: true}
	slices.Sort(g.a[:])

	for i, h := range gradientStops[t] {
		g.stops[i] = hexRGB(h)
	}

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
		return mix(g.stops[0], g.stops[1], frac(lo, mid, v)), true
	default:
		return mix(g.stops[1], g.stops[2], frac(mid, hi, v)), true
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

func mix(a, b RGB, f float64) RGB {
	return RGB{a.R + f*(b.R-a.R), a.G + f*(b.G-a.G), a.B + f*(b.B-a.B)}
}

// Stops are the colours at the three anchors (legend swatches).
func (g Gradient) Stops() [3]RGB { return g.stops }

// Legend is "p10 = 12 · p50 = 48 · p90 = 310" (or min/avg/max), each
// anchor formatted by format; a nil format prints the shortest decimal.
func Legend(m Mode, a Anchors, format func(float64) string) string {
	if format == nil {
		format = func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	}

	names := m.AnchorNames()
	parts := make([]string, len(names))

	for i, n := range names {
		parts[i] = n + " = " + format(a[i])
	}

	return strings.Join(parts, " · ")
}
