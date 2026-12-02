package app

import (
	"context"
	"errors"
	"strings"
)

// ViewPrompt is what the Preview tab says about a view before running
// its query: a title and why the preview costs a query, with its limits.
type ViewPrompt struct{ Title, Body string }

// ViewPromptFor describes the preview of a view of tableType ("VIEW" or
// "MATERIALIZED_VIEW") billed to project, of at most rows rows.
func ViewPromptFor(tableType, project string, rows int64) ViewPrompt {
	unit := " rows"
	if rows == 1 {
		unit = " row"
	}

	limits := "up to " + Count(uint64(max(rows, 0))) + unit + ", billed to " + project + ", cancelled after " + previewWait + "."

	if tableType == "MATERIALIZED_VIEW" {
		return ViewPrompt{
			Title: "This is a materialized view",
			Body:  "Its preview runs the materialized view's query: " + limits,
		}
	}

	return ViewPrompt{
		Title: "This is a view",
		Body:  "A view stores no rows, so its preview runs the view's query: " + limits,
	}
}

// EstimatingText shows while the preview's dry run runs.
const EstimatingText = "Estimating the scan…"

// EstimateText is the line under a view prompt once the dry run of its
// preview answered: the bytes it would scan, and whether limit (the
// preview's maximum bytes billed; 0 for none) would stop it, or why there
// is no estimate.
func EstimateText(bytes, limit int64, err error) string {
	if err == nil {
		text := "Scans about " + Bytes(bytes) + " (dry run). LIMIT does not reduce what a view's query reads."
		if limit > 0 && bytes > limit {
			text += " Your limit of " + Bytes(limit) + " would stop this query."
		}

		return text
	}

	why := strings.TrimSuffix(Explain(err).Summary(), ".")
	if errors.Is(err, context.DeadlineExceeded) {
		why = "the dry run took more than " + estimateWait
	}

	return "Could not estimate the scan: " + why + "."
}
