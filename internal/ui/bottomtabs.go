package ui

import "slices"

// Bottom-pane tabs. These are stable IDs, not positions: the segmented
// control shows them in bottomTabOrder, and a tab that is switched off
// has no segment at all. Panes, labels and saved names are indexed by
// ID, so a new tab takes the next ID whatever its position.
const (
	TabResults = iota
	TabJSON
	TabChart
	TabPlan
	TabGraph
	TabJob
	TabHistory
	TabLineage
	TabDiags

	tabCount
)

// bottomTabLabels names the bottom tabs, by ID, using concise labels across
// wide and narrow panes; fitBottomTabs tightens segment padding on narrow panes.
var (
	bottomTabLabels = []string{
		TabResults: "Results", TabJSON: "JSON", TabChart: "Chart", TabPlan: "Plan",
		TabGraph: "Graph", TabJob: "Job", TabHistory: "History", TabLineage: "Lineage",
		TabDiags: "Diags",
	}
	compactTabLabels = []string{
		TabResults: "Results", TabJSON: "JSON", TabChart: "Chart", TabPlan: "Plan",
		TabGraph: "Graph", TabJob: "Job", TabHistory: "History", TabLineage: "Lineage",
		TabDiags: "Diags",
	}
	// bottomTabNames are the saved names (UIState.BottomTab), stable
	// across releases, unlike the tab positions.
	bottomTabNames = []string{
		TabResults: "results", TabJSON: "json", TabChart: "chart", TabPlan: "plan",
		TabGraph: "graph", TabJob: "job", TabHistory: "history", TabLineage: "lineage",
		TabDiags: "diags",
	}
)

// bottomTabOrder lists the tab IDs in segment order. Lineage, when it is
// switched on, sits right after Chart, followed by Diags before the run tabs.
func bottomTabOrder(lineage bool) []int {
	order := make([]int, 0, tabCount)
	order = append(order, TabResults, TabJSON, TabChart)

	if lineage {
		order = append(order, TabLineage)
	}

	return append(order, TabDiags, TabPlan, TabGraph, TabJob, TabHistory)
}

// tabAt is the ID of segment seg, or -1 when there is no such segment.
func tabAt(order []int, seg int) int {
	if seg < 0 || seg >= len(order) {
		return -1
	}

	return order[seg]
}

// segOf is the segment of tab id, or -1 when the tab has none.
func segOf(order []int, id int) int { return slices.Index(order, id) }

// labelsOf gives the labels of order's tabs, in segment order.
func labelsOf(order []int, labels []string) []string {
	out := make([]string, len(order))
	for i, id := range order {
		out[i] = labels[id]
	}

	return out
}
