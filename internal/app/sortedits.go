package app

import "github.com/paulourio/bqui/internal/settings"

// Values of [ui.results] sort_edits_query: when a sort also edits the
// query's ORDER BY.
const (
	SortEditsAlways = "always"    // every ▲ or ▼
	SortEditsJobs   = "sort-jobs" // only sorts that run a job on the server
	SortEditsNever  = "never"
)

// SortEditsQuery reads [ui.results] sort_edits_query from the user file's
// [ui] table; a missing or invalid value gives SortEditsAlways (the
// table's warnings come with SpillLimit).
func SortEditsQuery(ui map[string]any) string {
	values, _ := settings.ReadUI(ui, "results")
	if v, ok := values["sort_edits_query"].(string); ok {
		return v
	}

	return SortEditsAlways
}
