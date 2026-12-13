//go:build darwin

package smoke

import (
	"context"
	"strings"
	"sync"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// smokeSearch answers every catalog search with two results the demo
// tree lacks, and records prefetches. The pinned project's result sits in
// a dataset its listing holds and no flow opens (new_york_taxi_trips has
// no table fixture): an earlier flow may have loaded the project, and a
// complete listing that lacks a hit's dataset drops the hit (the catalog
// index is the staler of the two), while an unopened dataset takes it.
type smokeSearch struct {
	mu       sync.Mutex
	prefetch []catalog.IndexScope
}

const (
	searchPinned   = "bigquery-public-data" // pinned in fake sessions
	searchUnpinned = "smoke-search-project"
	// searchPinnedDataset is in the pinned project's listing; no flow
	// opens it.
	searchPinnedDataset = "new_york_taxi_trips"
)

func (f *smokeSearch) Search(_ context.Context, _ catalog.SearchRequest, on func(catalog.SearchUpdate)) catalog.SearchUpdate {
	hits := []catalog.SearchHit{
		{Kind: catalog.SearchKindTable, Project: searchPinned, Dataset: searchPinnedDataset, Name: "orders_index", TableType: catalog.TableTypeTable},
		{Kind: catalog.SearchKindTable, Project: searchUnpinned, Dataset: "shop", Name: "order_items", TableType: catalog.TableTypeView},
	}
	cov := catalog.IndexCoverage{KnownDatasets: 9, IndexedDatasets: 4}

	on(catalog.SearchUpdate{Phase: catalog.SearchPhaseLocal, Hits: hits, Coverage: cov})

	return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone, Hits: hits, Coverage: cov}
}

func (f *smokeSearch) Prefetch(scope catalog.IndexScope) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prefetch = append(f.prefetch, scope)
}

type catalogSearchResult struct {
	Placed, Shown  bool   // both results in the model, and on screen
	Status         string // the status line after the search
	Prefetch       []catalog.IndexScope
	Cleared        bool   // the results are gone after the filter clears
	StatusAfter    string // the status line then
	PinnedLoadsNow bool   // the pinned project loads normally afterwards
	Err            string
}

// catalogSearchFlow types a filter that matches no demo name, with a
// fake catalog search: its results are placed in the tree, unfolded and
// counted in the status bar; picking one asks for a prefetch; clearing
// the filter removes them.
func catalogSearchFlow(s *ui.Shell, _ string) catalogSearchResult {
	var r catalogSearchResult

	fake := &smokeSearch{}
	m := s.Explorer.Model

	onMain(func() {
		s.Explorer.UseCatalogSearch(fake)
		s.Explorer.SetFilter("ordr")
	})

	defer onMain(func() { s.Explorer.UseCatalogSearch(nil) })

	var table, view uint64

	shown := func(id uint64) bool {
		return objc.Send[int64](s.Explorer.Outline.View, "rowForItem:", objc.Number(id)) >= 0
	}

	r.Placed = waitMain(loadTimeout, func() bool {
		var ok1, ok2 bool
		table, ok1 = m.Find(searchPinned, searchPinnedDataset, "orders_index")
		view, ok2 = m.Find(searchUnpinned, "shop", "order_items")

		return ok1 && ok2
	})

	r.Shown = r.Placed && waitMain(loadTimeout, func() bool { return shown(table) && shown(view) })

	onMain(func() {
		r.Status = s.Bar.Message().Text
		m.NoteSelected(view)
	})

	fake.mu.Lock()
	r.Prefetch = append(r.Prefetch, fake.prefetch...)
	fake.mu.Unlock()

	onMain(func() { s.Explorer.SetFilter("") })

	r.Cleared = waitMain(loadTimeout, func() bool {
		_, ok1 := m.Find(searchPinned, searchPinnedDataset, "orders_index")
		_, ok2 := m.Find(searchUnpinned, "", "")

		return !ok1 && !ok2
	})

	onMain(func() { r.StatusAfter = s.Bar.Message().Text })

	// The pinned project held a result; it must load as usual again.
	var pub uint64

	onMain(func() { pub, _ = m.Find(searchPinned, "", "") })

	if pub == 0 {
		r.Err = "the pinned project is gone"

		return r
	}

	onMain(func() { s.Explorer.Outline.Expand(pub, false) })

	r.PinnedLoadsNow = waitMain(loadTimeout, func() bool {
		_, ok := m.Find(searchPinned, "samples", "")

		return m.Loaded(pub) && ok
	})

	return r
}

func catalogSearchChecks(rep *Report, r catalogSearchResult) {
	rep.check("catalog-search-results", r.Placed && r.Shown && r.Status == "2 catalog results (4 of 9 datasets indexed)",
		"placed %v, on screen %v, status %q", r.Placed, r.Shown, r.Status)
	rep.check("catalog-search-prefetch", len(r.Prefetch) == 1 && r.Prefetch[0] == (catalog.IndexScope{Project: searchUnpinned, Dataset: "shop"}),
		"prefetches %v", r.Prefetch)
	rep.check("catalog-search-clear", r.Cleared && !strings.Contains(r.StatusAfter, "catalog result") && r.PinnedLoadsNow && r.Err == "",
		"results removed %v, status after %q, pinned project loads %v %s", r.Cleared, r.StatusAfter, r.PinnedLoadsNow, r.Err)
}

var _ app.CatalogSearch = (*smokeSearch)(nil)
