//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// explorerFixture lists the public and demo projects in s's explorer and
// opens the public project, samples, google_analytics_sample (then closes
// it again), the demo project and its scale dataset through the outline,
// as clicks on the disclosure triangles would.
type explorerFixture struct {
	pub, samples, ga, demo, scale uint64
}

func openExplorerFixture(t *testing.T, s *Shell) explorerFixture {
	t.Helper()

	p := s.Explorer
	m := p.Model

	onMain(t, func() { m.SetProjects([]string{"bigquery-public-data", app.FakeProject}) })

	find := func(project, dataset string) uint64 {
		t.Helper()

		var id uint64

		onMain(t, func() { id, _ = m.Find(project, dataset, "") })

		if id == 0 {
			t.Fatalf("no node %s.%s", project, dataset)
		}

		return id
	}

	expand := func(id uint64) {
		t.Helper()
		onMain(t, func() { p.Outline.Expand(id, false) })
		waitMain(t, "a container to load", func() bool { return m.Loaded(id) && p.Outline.IsExpanded(id) })
	}

	var f explorerFixture

	f.pub = find("bigquery-public-data", "")
	expand(f.pub)
	f.samples = find("bigquery-public-data", "samples")
	expand(f.samples)
	f.ga = find("bigquery-public-data", "google_analytics_sample")
	expand(f.ga)
	onMain(t, func() { p.Outline.Collapse(f.ga, false) })
	f.demo = find(app.FakeProject, "")
	expand(f.demo)
	f.scale = find(app.FakeProject, app.FakeScaleDataset)
	expand(f.scale)

	return f
}

// explorerView is what the outline shows: its row count, which fixture
// containers are expanded, and the recorded expansion.
type explorerView struct {
	rows     int64
	expanded [5]bool
	keys     []string
}

func viewOf(t *testing.T, s *Shell, f explorerFixture) explorerView {
	t.Helper()

	var v explorerView

	onMain(t, func() {
		o := s.Explorer.Outline
		v.rows = o.Rows()

		for i, id := range []uint64{f.pub, f.samples, f.ga, f.demo, f.scale} {
			v.expanded[i] = o.IsExpanded(id)
		}

		v.keys = s.Explorer.Model.ExpandedKeys()
	})

	return v
}

func sameView(a, b explorerView) bool {
	return a.rows == b.rows && a.expanded == b.expanded && slices.Equal(a.keys, b.keys)
}

// Clearing the filter shows the tree as it was before filtering: nodes the
// filter hid are expanded again, and google_analytics_sample, which the
// filter opened to show a match, is folded back (Finder and Xcode do the
// same). A whitespace-only filter shows the whole tree and keeps
// recording expansion.
func TestExplorerFilterRestoresExpansion(t *testing.T) {
	s := newReleaseShell(t)
	f := openExplorerFixture(t, s)
	p := s.Explorer

	before := viewOf(t, s, f)
	if want := [5]bool{true, true, false, true, true}; before.expanded != want {
		t.Fatalf("fixture expansion %v, want %v", before.expanded, want)
	}

	var selBefore, selAfter uint64

	onMain(t, func() {
		p.Outline.Select(f.samples)
		selBefore = p.Outline.Selected()
		p.SetFilter("shakes")
		p.SetFilter("ga_sess")
	})

	if on := viewOf(t, s, f); !on.expanded[2] {
		t.Fatalf("the filter did not open google_analytics_sample to show its match: %+v", on)
	}

	onMain(t, func() {
		p.SetFilter("")
		selAfter = p.Outline.Selected()
	})

	if after := viewOf(t, s, f); !sameView(after, before) {
		t.Errorf("after clearing the filter: %+v, want %+v", after, before)
	}

	if selAfter != selBefore {
		t.Logf("selection %d before filtering, %d after (not part of this fix)", selBefore, selAfter)
	}

	// Whitespace filters nothing, so expansion is the user's and recorded.
	onMain(t, func() {
		p.SetFilter("  ")
		p.Outline.Collapse(f.scale, false)
	})

	if v := viewOf(t, s, f); slices.Contains(v.keys, app.FakeProject+"."+app.FakeScaleDataset) {
		t.Errorf("a collapse under a whitespace filter was not recorded: keys %v", v.keys)
	}

	onMain(t, func() { p.SetFilter("") })
}

// Starred only hides rows as a filter does; turning it off shows the tree
// as it was.
func TestExplorerStarredOnlyRestoresExpansion(t *testing.T) {
	s := newReleaseShell(t)
	f := openExplorerFixture(t, s)
	p := s.Explorer

	before := viewOf(t, s, f)

	onMain(t, func() {
		info, _ := p.Model.Info(f.samples)
		p.ToggleStar(info)
		p.SetStarredOnly(true)
	})

	if on := viewOf(t, s, f); on.rows >= before.rows {
		t.Fatalf("starred only shows %d rows, want fewer than %d", on.rows, before.rows)
	}

	onMain(t, func() { p.SetStarredOnly(false) })

	if after := viewOf(t, s, f); !sameView(after, before) {
		t.Errorf("after starred only: %+v, want %+v", after, before)
	}
}

// A container open in the outline but not recorded (past the recorded
// cap, maxExpanded) stays open across a filter that never hid it: clearing
// folds only what the filter opened.
func TestExplorerFilterKeepsUnrecordedExpansion(t *testing.T) {
	s := newReleaseShell(t)
	f := openExplorerFixture(t, s)
	p := s.Explorer

	// samples stays open but is no longer recorded, as past the cap.
	onMain(t, func() { p.Model.SetExpanded(f.samples, false) })

	before := viewOf(t, s, f)
	if !before.expanded[1] || slices.Contains(before.keys, "bigquery-public-data.samples") {
		t.Fatalf("setup: samples expanded %v, keys %v", before.expanded[1], before.keys)
	}

	onMain(t, func() {
		p.SetFilter("shakes") // shows samples.shakespeare: samples stays listed
		p.SetFilter("")
	})

	if after := viewOf(t, s, f); !sameView(after, before) {
		t.Errorf("after clearing the filter: %+v, want %+v", after, before)
	}
}
