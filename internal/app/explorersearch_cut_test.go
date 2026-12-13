package app

import (
	"testing"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

// TestExplorerSearchHitsBeyondCutListing: a listing stopped at
// maxListedObjects may lack objects that exist, so every hit it lacks is
// placed in it, not only the first. An uncut listing (the control) takes
// none.
func TestExplorerSearchHitsBeyondCutListing(t *testing.T) {
	prev := maxListedObjects
	t.Cleanup(func() { maxListedObjects = prev })

	for _, cut := range []bool{true, false} {
		// p1 lists 2 datasets and d1 2 tables: a cap of 2 cuts both.
		maxListedObjects = 3
		if cut {
			maxListedObjects = 2
		}

		be := &truncBackend{
			datasets: []bq.Dataset{
				{Ref: bq.DatasetRef{Project: "p1", Dataset: "d1"}, Location: "US"},
				{Ref: bq.DatasetRef{Project: "p1", Dataset: "d2"}, Location: "US"},
			},
			tables: []bq.TableEntry{
				{Ref: bq.TableRef{Project: "p1", Dataset: "d1", Table: "t1"}, Type: "TABLE"},
				{Ref: bq.TableRef{Project: "p1", Dataset: "d1", Table: "t2"}, Type: "TABLE"},
			},
		}
		fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
			"xx": {
				{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d1", Name: "xx1", TableType: catalog.TableTypeTable},
				{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d1", Name: "xx2", TableType: catalog.TableTypeTable},
			},
			"dz": {
				{Kind: catalog.SearchKindDataset, Project: "p1", Dataset: "dz1"},
				{Kind: catalog.SearchKindDataset, Project: "p1", Dataset: "dz2"},
			},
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
		expandAndWait(t, e, l, find(t, e, l, "p1", "d1", ""))

		l.do(func() { e.SetFilter("xx") })
		waitSearch(t, done)

		if a, b := present(e, l, "p1", "d1", "xx1"), present(e, l, "p1", "d1", "xx2"); a != cut || b != cut {
			t.Errorf("cut=%v: table hits xx1=%v xx2=%v, want both %v", cut, a, b, cut)
		}

		l.do(func() { e.SetFilter("dz") })
		waitSearch(t, done)

		if a, b := present(e, l, "p1", "dz1", ""), present(e, l, "p1", "dz2", ""); a != cut || b != cut {
			t.Errorf("cut=%v: dataset hits dz1=%v dz2=%v, want both %v", cut, a, b, cut)
		}
	}
}
