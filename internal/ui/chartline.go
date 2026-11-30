package ui

// Line strokes, in points.
const (
	chartLineWidth  = 2.0 // every line's footprint
	chartCasedFill  = 1.0 // a cased line's fill, inside its casing
	chartLoneRadius = 3.0 // a series' lone point
)

// lineWidths is how a series' line is stroked (user decision 2,
// POLISH.md): an uncased line is a fill of chartLineWidth; a cased one
// (a fill low in contrast, colorscale's HasEdge) is a chartCasedFill
// fill inside an Edge casing of chartLineWidth, so every line has the
// same footprint. casing 0: none.
func lineWidths(cased bool) (casing, fill float64) {
	if cased {
		return chartLineWidth, chartCasedFill
	}

	return 0, chartLineWidth
}
