package ui

import "github.com/paulourio/bqui/internal/lineageview"

// stagesNote is the Execution graph's note when its layout left stages
// out: "Showing 2,000 of 2,345 stages". Empty when nothing was left out.
func stagesNote(shown, dropped int) string {
	if dropped <= 0 {
		return ""
	}

	return "Showing " + lineageview.Grouped(shown) + " of " + lineageview.Grouped(shown+dropped) + " stages"
}
