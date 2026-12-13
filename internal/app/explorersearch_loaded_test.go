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
