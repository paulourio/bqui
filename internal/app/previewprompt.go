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
// "MATERIALIZED_VIEW") billed to project.
func ViewPromptFor(tableType, project string) ViewPrompt {
	limits := "up to " + Count(PreviewQueryRows) + " rows, billed to " + project + ", cancelled after " + previewWait + "."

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
// preview answered: the bytes it would scan, or why there is no estimate.
func EstimateText(bytes int64, err error) string {
	if err == nil {
		return "Scans about " + Bytes(bytes) + " (dry run). LIMIT does not reduce what a view's query reads."
	}

	why := strings.TrimSuffix(Explain(err).Summary(), ".")
	if errors.Is(err, context.DeadlineExceeded) {
		why = "the dry run took more than " + estimateWait
	}

	return "Could not estimate the scan: " + why + "."
}
