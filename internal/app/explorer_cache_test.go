package app

import (
	"slices"
	"strings"
	"testing"
)

// loadedScale returns an explorer with the demo project, its 2,000-table
// dataset and a public dataset expanded.
func loadedScale(t *testing.T, be Backend) (e *Explorer, l *uiLoop, scale uint64) {
	t.Helper()

	e, l = newTestExplorer(t, be)
	l.do(func() { e.SetProjects([]string{FakeProject, fakePublic}) })

	expandAndWait(t, e, l, find(t, e, l, FakeProject, "", ""))
	scale = find(t, e, l, FakeProject, FakeScaleDataset, "")
	expandAndWait(t, e, l, scale)

	pub := find(t, e, l, fakePublic, "", "")
	expandAndWait(t, e, l, pub)
	expandAndWait(t, e, l, find(t, e, l, fakePublic, "samples", ""))

	return e, l, scale
}

// naiveVisible is the filter rule written out over the raw tree: a node is
// visible when its title contains q, an ancestor matches, or a descendant
// is visible. Placeholders never match.
func naiveVisible(tr *Tree, q string) map[uint64]bool {
	vis := map[uint64]bool{}

	var walk func(id uint64, ancestorMatch bool) bool

	walk = func(id uint64, ancestorMatch bool) bool {
		n, _ := tr.Node(id)
		match := n.Kind != KindPlaceholder && strings.Contains(strings.ToLower(n.Title), q)
		child := false

		for _, k := range n.Children {
			if walk(k, ancestorMatch || match) {
				child = true
			}
		}

		if match || ancestorMatch || child {
			vis[id] = true
		}

		return vis[id]
	}

	walk(RootID, false)

	return vis
}

func TestExplorerChildrenMatchNaiveFilter(t *testing.T) {
	e, l, _ := loadedScale(t, &FakeBackend{})

	for _, q := range []string{"", "table_1", "TABLE_19", "events", "samples", "shakes", "zzz"} {
		l.do(func() {
			e.SetFilter(q)

			lq := strings.ToLower(q)
			vis := naiveVisible(e.Tree(), lq)

			// Errorf, not Fatalf: this runs on the UI loop goroutine.
			var check func(id uint64) bool

			check = func(id uint64) bool {
				want := e.Tree().Children(id)
				if lq != "" {
					want = slices.DeleteFunc(want, func(k uint64) bool { return !vis[k] })
				}

				// Twice: the first call fills the cache, the second reads it.
				for range 2 {
					if got := e.Children(id); !slices.Equal(got, want) {
						t.Errorf("filter %q: Children(%d) = %d nodes, want %d", q, id, len(got), len(want))

						return false
					}
				}

				for _, k := range e.Tree().Children(id) {
					if !check(k) {
						return false
					}
				}

				return true
			}

			check(RootID)
		})
	}
}

func TestExplorerChildrenSliceSurvivesRefilter(t *testing.T) {
	e, l, scale := loadedScale(t, &FakeBackend{})

	l.do(func() {
		for _, step := range [][2]string{{"", "table_1"}, {"table_1", "table_19"}, {"table_19", ""}} {
			e.SetFilter(step[0])
			kids := e.Children(scale)
			before := slices.Clone(kids)

			e.SetFilter(step[1])
			_ = e.Children(scale)

			if !slices.Equal(kids, before) {
				t.Errorf("Children slice taken under %q changed after SetFilter(%q)", step[0], step[1])

				return
			}
		}
	})
}

func TestExplorerChildrenFollowTreeChanges(t *testing.T) {
	e, l, scale := loadedScale(t, &FakeBackend{})

	l.do(func() {
		n := len(e.Children(scale))
		e.Tree().Add(scale, KindTable, "zz_new", "")

		if got := len(e.Children(scale)); got != n+1 {
			t.Errorf("after Tree().Add: %d children, want %d", got, n+1)
		}
	})

	var old []uint64

	l.do(func() {
		old = slices.Clone(e.Children(scale))
		e.Refresh(scale)
	})
	expandAndWait(t, e, l, scale)

	l.do(func() {
		kids := e.Children(scale)
		if len(kids) != FakeScaleTables {
			t.Errorf("after Refresh: %d children, want %d", len(kids), FakeScaleTables)

			return
		}

		for _, k := range kids {
			if slices.Contains(old, k) {
				t.Errorf("after Refresh: child %d kept its old ID", k)

				return
			}
		}
	})
}

func TestExplorerEnumerationAllocs(t *testing.T) {
	e, l, scale := loadedScale(t, &FakeBackend{})

	l.do(func() {
		// Cold: every filter change drops the cache; one enumeration
		// copies the child list once, not once per index.
		cold := testing.AllocsPerRun(10, func() {
			e.SetFilter("")
			enumerate(e, scale)
		})
		if cold > 20 {
			t.Errorf("cold enumeration: %.0f allocs, want <= 20", cold)
		}

		e.SetFilter("table_1")
		enumerate(e, scale)

		warm := testing.AllocsPerRun(10, func() { enumerate(e, scale) })
		if warm > 1 {
			t.Errorf("warm filtered enumeration: %.0f allocs, want <= 1", warm)
		}
	})
}

func TestExplorerFindIgnoresFilter(t *testing.T) {
	e, l, scale := loadedScale(t, &FakeBackend{})

	l.do(func() { e.SetFilter("zzz") })

	if got := len(titles(e, l, scale)); got != 0 {
		t.Fatalf("filter zzz shows %d tables", got)
	}

	id := find(t, e, l, FakeProject, FakeScaleDataset, "table_1234")

	l.do(func() {
		if n, _ := e.Tree().Node(id); n.Title != "table_1234" || n.Parent != scale {
			t.Errorf("Find returned %q under %d", n.Title, n.Parent)
		}
	})
}

func TestExplorerFindFollowsRefresh(t *testing.T) {
	e, l, scale := loadedScale(t, &FakeBackend{})
	old := find(t, e, l, FakeProject, FakeScaleDataset, "table_0042")

	l.do(func() {
		e.Refresh(scale)

		if id, ok := e.Find(FakeProject, FakeScaleDataset, "table_0042"); ok {
			t.Errorf("Find while reloading = %d, want none", id)
		}
	})
	expandAndWait(t, e, l, scale)

	if id := find(t, e, l, FakeProject, FakeScaleDataset, "table_0042"); id == old {
		t.Errorf("Find after Refresh returned the stale ID %d", id)
	}
}

func TestExplorerFilterFoldsCaseCheaply(t *testing.T) {
	e, l, scale := loadedScale(t, &mixedCaseBackend{})

	l.do(func() { e.SetFilter("TABLE_000") })

	if got := titles(e, l, scale); len(got) != 10 || got[0] != "Table_0000" {
		t.Fatalf("filter table_000 shows %d tables (%v)", len(got), got)
	}

	l.do(func() {
		allocs := testing.AllocsPerRun(10, func() { e.SetFilter("table_000") })
		if allocs >= 500 {
			t.Errorf("one filter keystroke: %.0f allocs, want < 500", allocs)
		}
	})
}

// Refresh on a node that does not reload (a shard group) forgets its
// descendants without changing the tree, so Find must not keep returning
// them from the cached index.
func TestExplorerFindForgetsRefreshedShards(t *testing.T) {
	e, l := newTestExplorer(t, &FakeBackend{})
	l.do(func() { e.SetProjects([]string{fakePublic}) })
	expandAndWait(t, e, l, find(t, e, l, fakePublic, "", ""))

	ga := find(t, e, l, fakePublic, "google_analytics_sample", "")
	expandAndWait(t, e, l, ga)

	group := find(t, e, l, fakePublic, "google_analytics_sample", "ga_sessions_")
	shard := find(t, e, l, fakePublic, "google_analytics_sample", "ga_sessions_20170801")

	l.do(func() {
		e.Refresh(group)

		if id, ok := e.Find(fakePublic, "google_analytics_sample", "ga_sessions_20170801"); ok {
			t.Errorf("Find after Refresh of the shard group = %d (was %d), want none", id, shard)
		}
	})
}
