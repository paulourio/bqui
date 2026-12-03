package app

import (
	"context"
	"errors"
	"strings"

	"github.com/paulourio/bqui/internal/bq"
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

// FiltersText says which partitions a preview keeps, such as "Shows the
// most recent data of p.d.events (dt >= '2026-12-03'), which requires a
// partition filter."
func FiltersText(filters []PartitionFilter) string {
	parts := make([]string, len(filters))
	for i, f := range filters {
		parts[i] = f.Table.String() + " (" + f.Text() + ")"
	}

	if len(parts) == 1 {
		return "Shows the most recent data of " + parts[0] + ", which requires a partition filter."
	}

	return "Shows the most recent data of " + strings.Join(parts, ", ") + ", which require a partition filter."
}

// PreviewFilteredTitle is the title of a view preview with filters.
func PreviewFilteredTitle(ref bq.TableRef, filters []PartitionFilter) string {
	conds := make([]string, len(filters))
	for i, f := range filters {
		conds[i] = f.Text()
	}

	return "Preview of " + ref.String() + " where " + strings.Join(conds, " and ")
}

// EstimatingText shows while the preview's dry run runs.
const EstimatingText = "Estimating the scan…"

// EstimateText is the line under a view prompt once the dry run of its
// preview answered: the partitions it keeps, the bytes it would scan,
// and whether limit (the preview's maximum bytes billed; 0 for none)
// would stop it, or why there is no estimate.
func EstimateText(plan PreviewPlan, limit int64, err error) string {
	if err == nil {
		text := "Scans about " + Bytes(plan.Bytes) + " (dry run). LIMIT does not reduce what a view's query reads."
		if len(plan.Filters) > 0 {
			text = FiltersText(plan.Filters) + " " + text
		}

		if limit > 0 && plan.Bytes > limit {
			text += " Your limit of " + Bytes(limit) + " would stop this query."
		}

		return text
	}

	why := strings.TrimSuffix(Explain(err).Summary(), ".")
	switch {
	case errors.Is(err, errPartitionSearchSlow):
		why = "finding the most recent partition took more than " + searchWait
	case errors.Is(err, context.DeadlineExceeded):
		why = "the dry run took more than " + estimateWait
	}

	return "Could not estimate the scan: " + why + "."
}
