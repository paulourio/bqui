package chartdata

import (
	"math"
	"strconv"

	"github.com/paulourio/bqui/internal/numfmt"
)

// anchorMinDigits is the fewest significant digits a computed anchor
// shows.
const anchorMinDigits = 4

// AnchorFormat formats the three anchors of a heatmap's colour scale
// (colorscale.Legend's format argument). The rule:
//
//   - An anchor equal to a drawn cell's value is a data value (a minimum,
//     a maximum, a percentile that lands on a cell). It reads as hover
//     reads that cell (FormatAt): exact digits, or "≈" where the value
//     itself is approximate.
//   - Any other anchor (a mean, an interpolated percentile) is computed.
//     It is rounded to the fewest significant digits at which the three
//     anchors read apart, at least 4 and at most 15, shown in the axis
//     format, with "≈" when the rounding changed it.
//
// Building the function is O(cells), at most MaxHeatCols × MaxHeatRows;
// the function it returns is O(1).
func (c *Chart) AnchorFormat(anchors [3]float64) func(float64) string {
	type cell struct{ series, group int }

	data := make(map[float64]cell, 3)

	for k := range c.Series {
		for g, v := range c.Series[k].Values {
			for _, a := range anchors {
				if _, seen := data[a]; !seen && v == a {
					data[a] = cell{k, g}
				}
			}
		}
	}

	digits := apartDigits(anchors)
	f := c.AxisFormat()

	return func(v float64) string {
		if at, ok := data[v]; ok {
			return c.FormatAt(at.series, float64(at.group))
		}

		if math.IsNaN(v) || math.IsInf(v, 0) {
			return c.FormatY(-1, v)
		}

		return roundedAnchor(f, v, digits)
	}
}

// roundedAnchor is v at digits significant digits in format f, with "≈"
// when that is not v itself.
func roundedAnchor(f numfmt.Spec, v float64, digits int) string {
	text := strconv.FormatFloat(v, 'g', digits, 64)

	d, err := numfmt.Decimal(text)
	if err != nil {
		return text
	}

	s, err := f.Format(d)
	if err != nil {
		return text
	}

	if back, _ := strconv.ParseFloat(text, 64); back != v {
		return "≈" + s
	}

	return s
}

// apartDigits is the fewest significant digits, from anchorMinDigits up
// to 15, at which the distinct anchors print apart.
func apartDigits(a [3]float64) int {
	for d := anchorMinDigits; d < 15; d++ {
		if printsApart(a, d) {
			return d
		}
	}

	return 15
}

func printsApart(a [3]float64, digits int) bool {
	seen := make(map[string]float64, len(a))

	for _, v := range a {
		s := strconv.FormatFloat(v, 'g', digits, 64)
		if w, ok := seen[s]; ok && w != v {
			return false
		}

		seen[s] = v
	}

	return true
}
