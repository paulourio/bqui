// Package colorscale computes colour scales for numeric values, starting
// with the statistics a scale is anchored on: min, mean, max and the
// 10th, 50th and 90th percentiles over a bounded set of values.
//
// It imports only the standard library and is tested on Linux. Summarize
// is proportional to its input: call it off the main thread.
package colorscale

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
