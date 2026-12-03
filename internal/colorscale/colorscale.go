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
	return ratio(luminance(Over(fg, alpha, bg)), luminance(bg))
}

// ratio is the WCAG contrast ratio of two relative luminances.
func ratio(a, b float64) float64 {
	return (max(a, b) + 0.05) / (min(a, b) + 0.05)
}

// Mix is a + t·(b − a) in sRGB: a at t = 0, b at t = 1. t is clamped to
// [0, 1]; NaN reads as 0.
func Mix(a, b RGB, t float64) RGB {
	if !(t > 0) {
		return a
	}

	t = min(t, 1)

	return RGB{a.R + t*(b.R-a.R), a.G + t*(b.G-a.G), a.B + t*(b.B-a.B)}
}

// Over is fg at opacity alpha (clamped to [0, 1]; NaN reads as 1)
// composited over bg: the colour a translucent fg puts on screen.
func Over(fg RGB, alpha float64, bg RGB) RGB {
	if math.IsNaN(alpha) {
		alpha = 1
	}

	return Mix(bg, fg, alpha)
}

// MaxTextContrast is the highest minimum Readable meets: WCAG AA for
// small text. Over any background, white or black reaches at least
// √21 ≈ 4.58, so this minimum is always reachable.
const MaxTextContrast = 4.5

// Readable is the opaque colour closest to fg (drawn at opacity alpha)
// that reaches minRatio (clamped to [1, MaxTextContrast]) against bg:
// fg composited over bg when that already reaches it, otherwise that
// colour mixed toward black or white, whichever end needs the smaller
// mix. O(1): one bisection per end.
func Readable(fg RGB, alpha float64, bg RGB, minRatio float64) RGB {
	c, _, _ := readable(fg, alpha, bg, minRatio)

	return c
}

// readable is Readable plus the end it mixed toward and the fraction
// (t = 0 when the composite already meets the minimum).
func readable(fg RGB, alpha float64, bg RGB, minRatio float64) (out, end RGB, t float64) {
	if !(minRatio >= 1) {
		minRatio = 1
	}

	minRatio = min(minRatio, MaxTextContrast)
	c := Over(fg, alpha, bg)
	lb := luminance(bg)

	if ratio(luminance(c), lb) >= minRatio {
		return c, c, 0
	}

	// Moving toward either end the luminance is monotone in t, so the
	// mix reaches the minimum on the far side of bg from where the
	// target luminance lies: below dark or above light.
	dark := (lb+0.05)/minRatio - 0.05
	light := minRatio*(lb+0.05) - 0.05
	black, white := RGB{}, RGB{R: 1, G: 1, B: 1}

	best := math.Inf(1)
	out = c

	if dark >= 0 {
		if s := bisect(func(t float64) bool { return luminance(Mix(c, black, t)) <= dark }); s < best {
			best, out, end = s, Mix(c, black, s), black
		}
	}

	if light <= 1 {
		if s := bisect(func(t float64) bool { return luminance(Mix(c, white, t)) >= light }); s < best {
			best, out, end = s, Mix(c, white, s), white
		}
	}

	return out, end, best
}

// bisect is the smallest t in [0, 1] (to 1e-12) where ok, a predicate
// false then true as t grows, holds; ok(1) must hold.
func bisect(ok func(float64) bool) float64 {
	lo, hi := 0.0, 1.0

	for range 40 {
		mid := (lo + hi) / 2
		if ok(mid) {
			hi = mid
		} else {
			lo = mid
		}
	}

	return hi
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
