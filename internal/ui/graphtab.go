package ui

import "github.com/paulourio/bqui/internal/app"

// Exec Graph tab geometry.
const (
	// statementMinGraphW is the width the graph keeps beside the
	// statement pane, unless the tab is too narrow for both minimums.
	statementMinGraphW = 200.0
	// statementDividerW is the line between the statement pane and the
	// graph; statementDividerGrab widens the area that takes a drag by
	// this much on each side of it.
	statementDividerW    = 1.0
	statementDividerGrab = 3.0
)

// statementFit is the statement pane's width in a tab total points wide
// for the wanted width: the graph keeps statementMinGraphW, and the pane
// keeps app.MinStatementWidth over that, but never more than the tab.
func statementFit(total, want float64) float64 {
	w := max(min(want, total-statementDividerW-statementMinGraphW), app.MinStatementWidth)

	return max(min(w, total-statementDividerW), 0)
}
