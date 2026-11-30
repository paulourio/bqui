// Package colorscale computes colour scales for numeric values: the
// statistics a scale is anchored on (min, mean, max and the 10th, 50th and
// 90th percentiles over a bounded set of values) and the green–yellow–red
// gradient between three anchors, for light and dark themes; also a
// 12-colour categorical palette for telling series of values apart.
//
// It imports only the standard library and is tested on Linux. Summarize
// is proportional to its input: call it off the main thread. A Gradient
// colours one value in O(1), so a view may call At while drawing.
package colorscale

// Theme selects colours that read under the theme's label colour:
// contrast ≥ 4.5:1 with black on Light and white on Dark, both at 85 %
// opacity as macOS draws label text, so opaque text reads better still.
type Theme uint8

// Themes. Any other value reads as Light.
const (
	Light Theme = iota
	Dark
)

// RGB is an sRGB colour, components in [0, 1].
type RGB struct{ R, G, B float64 }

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
