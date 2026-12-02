package ui

import (
	"math"

	"github.com/paulourio/bqui/internal/results"
)

// jsonFitOver is how far past the characters a row view shows the
// inspector lays out a row's JSON: a line slightly too long scrolls a
// little rather than breaking a container that almost fits.
const jsonFitOver = 1.05

// jsonFitColumns is the layout width of a row's JSON in a view that shows
// visible characters across: jsonFitOver of them, at least
// results.MinColumns and at most limit (json_width). A view not laid out
// yet (visible ≤ 0) gets limit.
func jsonFitColumns(visible float64, limit int) int {
	if visible <= 0 {
		return limit
	}

	return min(max(int(math.Floor(visible*jsonFitOver)), results.MinColumns), limit)
}
