package ui

import (
	"slices"
	"testing"
)

func TestBottomTabOrder(t *testing.T) {
	off := bottomTabOrder(false)
	if want := []int{TabResults, TabJSON, TabChart, TabDiags, TabPlan, TabGraph, TabJob, TabHistory}; !slices.Equal(off, want) {
		t.Fatalf("order without lineage = %v, want %v", off, want)
	}

	on := bottomTabOrder(true)
	if want := []int{TabResults, TabJSON, TabChart, TabLineage, TabDiags, TabPlan, TabGraph, TabJob, TabHistory}; !slices.Equal(on, want) {
		t.Fatalf("order with lineage = %v, want %v", on, want)
	}

	for _, order := range [][]int{off, on} {
		for seg, id := range order {
			if tabAt(order, seg) != id || segOf(order, id) != seg {
				t.Errorf("segment %d ↔ tab %d does not round-trip in %v", seg, id, order)
			}
		}

		if tabAt(order, -1) != -1 || tabAt(order, len(order)) != -1 {
			t.Errorf("tabAt out of range in %v", order)
		}
	}

	if segOf(off, TabLineage) != -1 {
		t.Errorf("segOf(lineage) without lineage = %d, want -1", segOf(off, TabLineage))
	}
}

// The saved names and the IDs must not move: a saved "plan" stays the
// Plan tab whatever the order.
func TestBottomTabNamesStable(t *testing.T) {
	want := map[int]string{
		TabResults: "results", TabJSON: "json", TabChart: "chart", TabPlan: "plan",
		TabGraph: "graph", TabJob: "job", TabHistory: "history", TabLineage: "lineage",
		TabDiags: "diags",
	}

	for id, name := range want {
		if bottomTabNames[id] != name {
			t.Errorf("name of tab %d = %q, want %q", id, bottomTabNames[id], name)
		}
	}

	if TabPlan != 3 || TabHistory != 6 || TabLineage != 7 || TabDiags != 8 {
		t.Errorf("tab IDs moved: plan %d, history %d, lineage %d, diags %d", TabPlan, TabHistory, TabLineage, TabDiags)
	}

	for _, labels := range [][]string{bottomTabLabels, compactTabLabels, bottomTabNames} {
		if len(labels) != tabCount {
			t.Errorf("%d labels for %d tabs", len(labels), tabCount)
		}
	}

	wantLabels := []string{"Results", "JSON", "Chart", "Lineage", "Diags", "Plan", "Graph", "Job", "History"}
	if got := labelsOf(bottomTabOrder(true), bottomTabLabels); !slices.Equal(got, wantLabels) {
		t.Errorf("labels with lineage = %v, want %v", got, wantLabels)
	}
}
