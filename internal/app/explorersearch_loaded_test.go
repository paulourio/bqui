package app

import (
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

// waitLoaded waits until id is no longer loading.
func waitLoaded(t *testing.T, e *Explorer, l *uiLoop, id uint64) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		var loading bool

		l.do(func() { loading = e.Loading(id) })

		if !loading {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatalf("node %d kept loading", id)
}

// TestExplorerSearchHitsStayOutOfLoadedListings: a catalog hit is placed
// only under a container that has not loaded. Once a load shows the real
// listing, a hit that listing lacks is not shown there, and the search's
// nodes leave nothing behind (LoadedTables) when the filter clears.
func TestExplorerSearchHitsStayOutOfLoadedListings(t *testing.T) {
	be := seedBackend()
	be.tables = append(be.tables, bq.TableEntry{
		Ref: bq.TableRef{Project: "p9", Dataset: "shop", Table: "orders"}, Type: "TABLE",
	})
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"zz":   {{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d2", Name: "zz", TableType: catalog.TableTypeTable}},
		"ordr": {{Kind: catalog.SearchKindTable, Project: "p9", Dataset: "shop", Name: "orders", TableType: catalog.TableTypeTable}},
		"nods": {{Kind: catalog.SearchKindDataset, Project: "p1", Dataset: "gone"}},
	}}

	e, l := newTestExplorer(t, be)
	done := make(chan SearchStatus, 16)

	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))

	// Control: d2 is listed but not loaded, so the hit is placed in it.
	l.do(func() { e.SetFilter("zz") })
	waitSearch(t, done)

	if !present(e, l, "p1", "d2", "zz") {
		t.Fatal("the hit in unloaded d2 was not placed")
	}

	// Loading d2 under the filter shows its real listing, without zz.
	d2 := find(t, e, l, "p1", "d2", "")
	l.do(func() { e.Refresh(d2) })
	waitLoaded(t, e, l, d2)

	if present(e, l, "p1", "d2", "zz") {
		t.Error("zz is placed in loaded d2, whose listing lacks it")
	}

	// A new search for zz does not place it in loaded d2 either.
	l.do(func() { e.SetFilter("") })
	l.do(func() { e.SetFilter("zz") })
	waitSearch(t, done)

	if present(e, l, "p1", "d2", "zz") {
		t.Error("a new search placed zz in loaded d2")
	}

	// A dataset hit the loaded project's listing lacks is not placed.
	l.do(func() { e.SetFilter("nods") })
	waitSearch(t, done)

	if present(e, l, "p1", "gone", "") {
		t.Error("dataset hit placed in loaded p1, whose listing lacks it")
	}

	// p9 is not pinned: the search adds it; opening its dataset loads
	// tables, and clearing the filter removes them all.
	l.do(func() { e.SetFilter("ordr") })
	waitSearch(t, done)

	shop := find(t, e, l, "p9", "shop", "")
	l.do(func() { e.Refresh(shop) })
	waitLoaded(t, e, l, shop)

	var during, after bool

	l.do(func() {
		for _, tbl := range e.LoadedTables() {
			during = during || tbl.Project == "p9"
		}
	})

	l.do(func() { e.SetFilter("") })
	l.do(func() {
		for _, tbl := range e.LoadedTables() {
			after = after || tbl.Project == "p9"
		}
	})

	if !during {
		t.Error("control: opening p9.shop loaded no tables")
	}

	if after {
		t.Error("p9.shop's tables stay in LoadedTables after the search removed it")
	}
}

// TestExplorerSearchHitsNewerThanListing: a hit a loaded listing lacks is
// placed when it was created after that listing loaded (less two minutes
// of clock skew), such as a table a query just made; one created before
// it is a deleted object or a stale catalog entry and stays out, as does
// a hit without a creation time.
func TestExplorerSearchHitsNewerThanListing(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	hit := func(kind catalog.SearchObjectKind, dataset, name string, created time.Time) []catalog.SearchHit {
		h := catalog.SearchHit{Kind: kind, Project: "p1", Dataset: dataset, Name: name, CreationTime: created}
		if kind == catalog.SearchKindTable {
			h.TableType = catalog.TableTypeTable
		}

		return []catalog.SearchHit{h}
	}

	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"fresh":   hit(catalog.SearchKindTable, "d2", "fresh", t0.Add(time.Minute)),
		"skewed":  hit(catalog.SearchKindTable, "d2", "skewed", t0.Add(-time.Minute)),
		"phantom": hit(catalog.SearchKindTable, "d2", "phantom", t0.Add(-time.Hour)),
		"edge":    hit(catalog.SearchKindTable, "d2", "edge", t0.Add(-listingSkew)),
		"untimed": hit(catalog.SearchKindTable, "d2", "untimed", time.Time{}),
		"newds":   hit(catalog.SearchKindDataset, "newds", "", t0.Add(time.Minute)),
		"oldds":   hit(catalog.SearchKindDataset, "oldds", "", t0.Add(-time.Hour)),
		"newin":   hit(catalog.SearchKindTable, "newer", "t", t0.Add(time.Minute)),
	}}

	e, l := newTestExplorer(t, seedBackend())
	done := make(chan SearchStatus, 16)

	l.do(func() {
		e.now = func() time.Time { return t0 }
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))

	d2 := find(t, e, l, "p1", "d2", "")
	l.do(func() { e.Refresh(d2) })
	waitLoaded(t, e, l, d2)

	cases := []struct {
		search, dataset, name string
		want                  bool
	}{
		{"fresh", "d2", "fresh", true},
		{"skewed", "d2", "skewed", true},
		{"phantom", "d2", "phantom", false},
		{"edge", "d2", "edge", false},
		{"untimed", "d2", "untimed", false},
		{"newds", "newds", "", true},
		{"oldds", "oldds", "", false},
		{"newin", "newer", "t", true},
	}

	for _, c := range cases {
		l.do(func() { e.SetFilter(c.search) })
		waitSearch(t, done)

		if got := present(e, l, "p1", c.dataset, c.name); got != c.want {
			t.Errorf("%s: placed %v, want %v", c.search, got, c.want)
		}
	}

	// Reloading d2 replaces the placed hit with the real listing, which
	// is now newer than the hit.
	l.do(func() { e.SetFilter("fresh") })
	waitSearch(t, done)

	l.do(func() { e.now = func() time.Time { return t0.Add(time.Hour) } })
	l.do(func() { e.Refresh(d2) })
	waitLoaded(t, e, l, d2)

	if present(e, l, "p1", "d2", "fresh") {
		t.Error("fresh stays in d2 after a reload whose listing lacks it")
	}
}
