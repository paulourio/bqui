package ui

import (
	"fmt"
	"math"
	"slices"

	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/theme"
)

// heatSteps is how many colours a heatmap draws its cells in: the
// gradient cut into 64 equal steps, so a redraw of the cells needs at
// most 65 colours whatever their number. Step 0 is the low colour, the
// middle step the middle one and the last the high one.
const heatSteps = 65

// heatStep is the step of v's colour on the gradient over a, as
// colorscale.Gradient.At places it (to the nearest step): the low colour
// at or below the low anchor, the high colour at or above the high one,
// the middle colour when the anchors are all equal. ok is false for a
// value or anchor that is not finite. O(1).
func heatStep(a colorscale.Anchors, v float64) (int, bool) {
	slices.Sort(a[:])

	if !finite(v) || !finite(a[0]) || !finite(a[1]) || !finite(a[2]) {
		return 0, false
	}

	var t float64 // 0 at the low colour, 1/2 at the middle, 1 at the high

	switch {
	case a[0] == a[2]:
		t = 0.5
	case v <= a[0]:
		t = 0
	case v >= a[2]:
		t = 1
	case v < a[1]:
		t = 0.5 * (v - a[0]) / (a[1] - a[0])
	default:
		t = 0.5 + 0.5*(v-a[1])/(a[2]-a[1])
	}

	return int(math.Round(t * (heatSteps - 1))), true
}

// heatColors are the colours of the steps between stops (low, middle,
// high), interpolated in sRGB as colorscale.Gradient does.
func heatColors(stops [3]colorscale.RGB) [heatSteps]colorscale.RGB {
	var out [heatSteps]colorscale.RGB

	lerp := func(a, b colorscale.RGB, f float64) colorscale.RGB {
		return colorscale.RGB{R: a.R + (b.R-a.R)*f, G: a.G + (b.G-a.G)*f, B: a.B + (b.B-a.B)*f}
	}

	const mid = (heatSteps - 1) / 2

	for k := range out {
		if k <= mid {
			out[k] = lerp(stops[0], stops[1], float64(k)/mid)
		} else {
			out[k] = lerp(stops[1], stops[2], float64(k-mid)/mid)
		}
	}

	return out
}

// heatStops are the theme's colour-scale stops for an appearance, as
// colorscale takes them; a stop that does not parse takes the built-in
// theme's.
func heatStops(t *theme.Theme, dark bool) [3]colorscale.RGB {
	def := theme.Default().Palette(dark).Scale
	sc := def

	if t != nil {
		sc = t.Palette(dark).Scale
	}

	var out [3]colorscale.RGB

	for i, pair := range [3][2]string{{sc.Low, def.Low}, {sc.Mid, def.Mid}, {sc.High, def.High}} {
		c, err := theme.ParseColor(pair[0])
		if err != nil {
			c, _ = theme.ParseColor(pair[1])
		}

		out[i] = colorscale.RGB{R: c.R, G: c.G, B: c.B}
	}

	return out
}

// heatMinScale is the lowest backing scale a heatmap's image is drawn
// at to fit appkit.MaxImagePixels: a quarter of a pixel a point. A plot
// that needs less is not drawn, with a note.
const heatMinScale = 0.25

// heatMaxPixels is appkit.MaxImagePixels, the most pixels a heatmap's
// image has (this file builds on Linux, without appkit).
const heatMaxPixels = 16 << 20

// fitScale is the highest scale, at most scale, at which an image of
// w × h points has at most heatMaxPixels pixels (each side rounded up);
// 0 when that is below heatMinScale. O(1).
func fitScale(w, h, scale float64) float64 {
	if !(w > 0 && h > 0 && scale > 0) {
		return 0
	}

	px := func(s float64) float64 { return math.Ceil(w*s) * math.Ceil(h*s) }

	if px(scale) <= heatMaxPixels {
		if scale < heatMinScale {
			return 0
		}

		return scale
	}

	if px(heatMinScale) > heatMaxPixels {
		return 0
	}

	lo := heatMinScale
	hi := min(scale, math.Sqrt(heatMaxPixels/(w*h)))
	if hi < lo {
		hi = lo
	}

	for range 48 {
		mid := 0.5 * (lo + hi)
		if px(mid) <= heatMaxPixels {
			lo = mid
		} else {
			hi = mid
		}
	}

	return lo
}

// cellSpan is the extent of cell i in a line of cells step points
// apart, with its edges on the device pixels of an image at scale, so
// that neighbouring cells meet without an antialiased seam. With gap,
// it ends a point (in whole pixels, at least one) before the next cell
// starts, so large cells read apart. O(1).
func cellSpan(i int, step, scale float64, gap bool) (lo, hi float64) {
	lo = math.Round(float64(i)*step*scale) / scale
	hi = math.Round(float64(i+1)*step*scale) / scale

	if g := max(math.Round(scale), 1) / scale; gap && hi-lo > g {
		hi -= g
	}

	return lo, hi
}

// heatRowsShown is how many of a heatmap's n rows a plot plotH points
// high shows: rows are at least chartdata.MinBarPx high, as columns are
// wide, and the first ones in row order show (by default the largest
// series). O(1).
func heatRowsShown(n int, plotH float64) int {
	return max(min(n, int(plotH/chartdata.MinBarPx)), 0)
}

// heatRowsNote is the note of a heatmap that shows shown of its n rows.
func heatRowsNote(shown, n int) string {
	return fmt.Sprintf("Showing %d of %d rows (%g px each)", shown, n, chartdata.MinBarPx) // px, as chartdata's column note
}

// heatMode is the colorscale mode of a heatmap's colour pick.
func heatMode(h chartdata.HeatColors) colorscale.Mode {
	if h == chartdata.GradientPercentiles {
		return colorscale.Percentiles
	}

	return colorscale.MinAvgMax
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// heatInkWhite reports whether a cell value reads better in white than
// in black on bg: the one of higher contrast.
func heatInkWhite(bg colorscale.RGB) bool {
	white, black := colorscale.RGB{R: 1, G: 1, B: 1}, colorscale.RGB{}

	return colorscale.Contrast(white, 1, bg) > colorscale.Contrast(black, 1, bg)
}

// heatValuePad is the room, in points, a cell keeps on each side of its
// value.
const heatValuePad = 3.0

// heatValueTexts are the values of a heatmap's shown cells as text,
// row-major (rows × cols, "" for a cell without a value), or nil when
// they do not all fit: the cells are drawn with values only when the
// widest value fits every cell, so no cell is left blank for its width.
// text(r, g) is cell (r, g)'s value ("" for none); width measures a
// text. cellW and cellH are a cell's size, lineH a text line's height.
// Each distinct text is measured once, and the first that does not fit
// stops the walk. O(cells); cells are at least heatValueMinW wide here,
// so a plot shows a few thousand of them at most.
func heatValueTexts(rows, cols int, cellW, cellH, lineH float64,
	text func(r, g int) string, width func(string) float64,
) []string {
	if rows <= 0 || cols <= 0 || cellH < lineH || cellW < heatValueMinW {
		return nil
	}

	out := make([]string, rows*cols)
	fits := map[string]bool{"": true}
	some := false

	for r := range rows {
		for g := range cols {
			s := text(r, g)
			if _, seen := fits[s]; !seen {
				if width(s)+2*heatValuePad > cellW {
					return nil
				}

				fits[s] = true
			}

			out[r*cols+g], some = s, some || s != ""
		}
	}

	if !some {
		return nil
	}

	return out
}

// heatValueMinW is the narrowest cell, in points, that can show a value:
// one digit and the padding.
const heatValueMinW = 2*heatValuePad + 6
