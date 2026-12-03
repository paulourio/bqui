//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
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

	// The filter hid the selected samples; clearing selects it again.
	if selAfter != selBefore || selBefore != f.samples {
		t.Errorf("selection %d before filtering, %d after; want samples %d", selBefore, selAfter, f.samples)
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

// flushMain lets deferred outline callbacks (selection) run.
func flushMain(t *testing.T) {
	t.Helper()
	onMain(t, func() {})
	onMain(t, func() {})
}

// rowOf is item's row in the outline, -1 when hidden.
func rowOf(o *appkit.Outline, item uint64) int64 {
	return objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
}

// An item picked while filtering stays selected and in view after the
// filter clears, its parents opened (Xcode does the same), without the
// reselection acting as a click.
func TestExplorerFilterKeepsSelectionInView(t *testing.T) {
	s := newReleaseShell(t)
	f := openExplorerFixture(t, s)
	p := s.Explorer
	before := viewOf(t, s, f)

	var shard uint64

	onMain(t, func() {
		p.SetFilter("ga_sess")
		shard, _ = p.Model.Find("bigquery-public-data", "google_analytics_sample", "ga_sessions_")
		p.Outline.Select(shard)
	})
	flushMain(t)
	// The click opened the shard group; fold it, so a reselection that
	// acted as a click would show by opening it again.
	onMain(t, func() { p.Outline.Collapse(shard, false) })
	flushMain(t)

	var (
		sel               uint64
		row               int64
		gaOpen, shardOpen bool
		current           string
	)

	onMain(t, func() { p.SetFilter("") })
	flushMain(t)
	onMain(t, func() {
		sel, row, gaOpen = p.Outline.Selected(), rowOf(p.Outline, shard), p.Outline.IsExpanded(f.ga)
		shardOpen, current = p.Outline.IsExpanded(shard), s.Inspector.Current().FullID()
	})

	if shard == 0 || sel != shard || row < 0 || !gaOpen || shardOpen || current != "bigquery-public-data.google_analytics_sample.ga_sessions_" {
		t.Errorf("after clearing: selection %d (want %d), row %d, google_analytics_sample open %v, shard group open %v (want folded), inspector %q",
			sel, shard, row, gaOpen, shardOpen, current)
	}

	if after := viewOf(t, s, f); !slices.Equal(after.keys, before.keys) {
		t.Errorf("revealing recorded expansion: keys %v, want %v", after.keys, before.keys)
	}

	// A dataset picked while filtering: the reselection must not expand
	// it, as a click on its name would. It is folded first, so the filter
	// is what opens it.
	onMain(t, func() { p.Outline.Collapse(f.ga, false) })
	onMain(t, func() {
		p.SetFilter("google_analytics")
		p.Outline.Select(f.ga)
	})
	flushMain(t)
	onMain(t, func() { p.SetFilter("") })
	flushMain(t)
	onMain(t, func() { sel, gaOpen = p.Outline.Selected(), p.Outline.IsExpanded(f.ga) })

	if after := viewOf(t, s, f); sel != f.ga || gaOpen || !slices.Equal(after.keys, before.keys) {
		t.Errorf("dataset: selection %d (want %d), expanded %v (want folded), keys %v (want %v)",
			sel, f.ga, gaOpen, after.keys, before.keys)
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
