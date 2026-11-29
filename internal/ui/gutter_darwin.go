//go:build darwin

package ui

import (
	"math"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

const (
	gutterID       = "__row"
	gutterTitle    = "Row"
	gutterMinWidth = 32.0
)

// rowGutterWidth is the width of a grid's "Row" column: its title or the
// widest row number up to rows, whichever is wider, at t's font size,
// plus the cell padding.
func rowGutterWidth(t *appkit.Table, rows int64) float64 {
	w := max(t.MeasureTextWidth(widestCount(rows), false), appkit.TextWidth(gutterTitle, appkit.FontHeader))

	return max(gutterMinWidth, math.Ceil(w+colPadding))
}

// widestCount is the row number as the gutter writes it (app.Count), with
// every digit set to 8, so its width covers any row number of that length
// in a font whose digits are not all equally wide.
func widestCount(rows int64) string {
	s := app.Count(uint64(max(rows, 1)))

	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return '8'
		}

		return r
	}, s)
}
