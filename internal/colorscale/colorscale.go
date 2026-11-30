// Package colorscale computes colour scales for numeric values: the
// statistics a scale is anchored on (min, mean, max and the 10th, 50th and
// 90th percentiles over a bounded set of values) and a gradient between
// three caller-given colours at three anchors; also 12-colour categorical
// palettes for telling series of values apart, and the WCAG contrast of
// text over a colour.
//
// It imports only the standard library and is tested on Linux. Summarize
// is proportional to its input: call it off the main thread. A Gradient
// colours one value in O(1), so a view may call At while drawing.
package colorscale

import "math"

// Theme selects a categorical palette's variant for the plot background:
// #FFFFFF on Light, #1E1E1E on Dark.
type Theme uint8

// Themes. Any other value reads as Light.
const (
	Light Theme = iota
	Dark
)

// RGB is an sRGB colour, components in [0, 1].
type RGB struct{ R, G, B float64 }

// Contrast is the WCAG 2 contrast ratio, 1 to 21, of text colour fg drawn
// at opacity alpha (clamped to [0, 1]; 1 is opaque) over background bg.
// macOS draws label text at about 0.85.
func Contrast(fg RGB, alpha float64, bg RGB) float64 {
	alpha = min(max(alpha, 0), 1)
	if math.IsNaN(alpha) {
		alpha = 1
	}

	text := RGB{bg.R + alpha*(fg.R-bg.R), bg.G + alpha*(fg.G-bg.G), bg.B + alpha*(fg.B-bg.B)}
	lt, lb := luminance(text), luminance(bg)

	return (max(lt, lb) + 0.05) / (min(lt, lb) + 0.05)
}

// luminance is the WCAG relative luminance of c.
func luminance(c RGB) float64 {
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}

// linear is an sRGB component in linear light.
func linear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}

	return math.Pow((v+0.055)/1.055, 2.4)
}

// Mode is how a scale picks its three anchors.
type Mode uint8

// Modes. Any other value reads as MinAvgMax.
const (
	MinAvgMax   Mode = iota // green at the minimum, yellow at the mean, red at the maximum
	Percentiles             // green at p10, yellow at p50, red at p90
)

// Title is the menu text: "Gradient Min-Avg-Max", "Gradient Percentiles (10-50-90)".
func (m Mode) Title() string {
	if m == Percentiles {
		return "Gradient Percentiles (10-50-90)"
	}

	return "Gradient Min-Avg-Max"
}

// AnchorNames are the legend names: {"min", "avg", "max"} or {"p10", "p50", "p90"}.
func (m Mode) AnchorNames() [3]string {
	if m == Percentiles {
		return [3]string{"p10", "p50", "p90"}
	}

	return [3]string{"min", "avg", "max"}
}
