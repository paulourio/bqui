package lineageview

// FontMetrics measures text in one font without AppKit: the advance of
// each printable ASCII character, one advance for every other character
// (the font's widest, so non-ASCII labels never come out short), and the
// line height. The view captures them on the main thread, so labels can
// be measured on the build goroutine. Kerning is ignored; the drawing
// clips each label to its box.
type FontMetrics struct {
	ASCII [95]float64 // advances of ' ' (32) to '~' (126)
	Other float64
	Line  float64
}

// Width is s's width in the font.
func (m FontMetrics) Width(s string) float64 {
	var w float64

	for _, r := range s {
		if r >= ' ' && r <= '~' {
			w += m.ASCII[r-' ']
		} else {
			w += m.Other
		}
	}

	return w
}

// Metrics are the fonts the canvas draws with, at the interface size
// Scale (the interface size over the default one).
type Metrics struct {
	Title, Detail, Badge FontMetrics
	Scale                float64
}

// FixedMetrics are metrics with every character as wide as advance
// times the font size factor, for tests and for a view that has not
// captured its fonts yet.
func FixedMetrics(scale float64) Metrics {
	font := func(size float64) FontMetrics {
		m := FontMetrics{Other: size * 0.9 * scale, Line: size * 1.25 * scale}
		for i := range m.ASCII {
			m.ASCII[i] = size * 0.6 * scale
		}

		return m
	}

	return Metrics{Title: font(TitleSize), Detail: font(DetailSize), Badge: font(BadgeSize), Scale: scale}
}

// Text sizes at the default interface size; the view scales them.
const (
	TitleSize  = 12.0
	DetailSize = 10.5
	BadgeSize  = 9.5
)
