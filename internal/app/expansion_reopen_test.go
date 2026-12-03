package app

import (
	"slices"
	"testing"
)

// After a filter clears, the containers the user had open come back,
// parents first; one the user closed, or never opened, stays closed.
// Recorded keys under a container that has not loaded wait for it.
func TestExplorerReopensExpanded(t *testing.T) {
	e, l := newTestExplorer(t, &FakeBackend{})
	l.do(func() { e.SetProjects([]string{"bigquery-public-data", FakeProject}) })

	pub := find(t, e, l, "bigquery-public-data", "", "")
	expandAndWait(t, e, l, pub)

	samples := find(t, e, l, "bigquery-public-data", "samples", "")
	expandAndWait(t, e, l, samples)

	ga := find(t, e, l, "bigquery-public-data", "google_analytics_sample", "")
	expandAndWait(t, e, l, ga)

	var got []uint64

	l.do(func() {
		e.SetExpanded(pub, true)
		e.SetExpanded(samples, true)
		e.SetExpanded(ga, true)
		e.SetExpanded(ga, false) // closed by the user before filtering
		e.SetFilter("shakes")
		e.SetFilter("")
		got = e.ReopenExpanded()
	})

	// Null control: the demo project and ga, never or no longer open, are
	// not returned.
	if want := []uint64{pub, samples}; !slices.Equal(got, want) {
		t.Fatalf("ReopenExpanded = %v, want %v (pub, samples)", got, want)
	}

	// Re-listing the projects builds new, unloaded nodes: only the project
	// comes back now, and samples waits for it to load.
	l.do(func() {
		e.SetProjects([]string{"bigquery-public-data", FakeProject})
		e.exp.pending = map[string]bool{} // drop what re-listing asked for
		got = e.ReopenExpanded()
	})

	pub = find(t, e, l, "bigquery-public-data", "", "")
	if want := []uint64{pub}; !slices.Equal(got, want) {
		t.Fatalf("unloaded: ReopenExpanded = %v, want %v", got, want)
	}

	expandAndWait(t, e, l, pub)

	samples = find(t, e, l, "bigquery-public-data", "samples", "")

	var pending []uint64

	l.do(func() { pending = e.PendingExpansions(pub) })

	if want := []uint64{samples}; !slices.Equal(pending, want) {
		t.Fatalf("pending under the loaded project = %v, want %v (samples)", pending, want)
	}

	// Nothing recorded: nothing to reopen.
	l.do(func() {
		e.ResetExpansion()
		got = e.ReopenExpanded()
	})

	if len(got) != 0 {
		t.Fatalf("after ResetExpansion: ReopenExpanded = %v, want none", got)
	}
}
