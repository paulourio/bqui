package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

// fakeSearch answers every search with the hits set for its bare terms (see
// searchKey), all of them whatever the request's limit (so the explorer's own
// cap is tested), reporting a local phase first, and records the requests'
// keys and predicates and the prefetches.
type fakeSearch struct {
	mu        sync.Mutex
	hits      map[string][]catalog.SearchHit
	queries   []string
	preds     []catalog.SearchPredicate
	reqs      []catalog.SearchRequest
	prefetch  []catalog.IndexScope
	remoteErr error
}

// searchKey names a search by its bare terms, which is how the tests key hits.
func searchKey(p catalog.SearchPredicate) string { return strings.Join(p.Any.Must, " ") }

func (f *fakeSearch) Search(_ context.Context, req catalog.SearchRequest, on func(catalog.SearchUpdate)) catalog.SearchUpdate {
	key := searchKey(req.Predicate)

	f.mu.Lock()
	f.queries = append(f.queries, key)
	f.preds = append(f.preds, req.Predicate)
	f.reqs = append(f.reqs, req)
	hits := f.hits[key]
	err := f.remoteErr
	f.mu.Unlock()

	on(catalog.SearchUpdate{Phase: catalog.SearchPhaseLocal, Hits: hits})

	return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone, Hits: hits, Err: err}
}

func (f *fakeSearch) Prefetch(scope catalog.IndexScope) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prefetch = append(f.prefetch, scope)
}

// searchExplorer is an explorer over seedBackend with pinned p1, a fake
// search and a channel of finished searches.
func searchExplorer(t *testing.T, fs *fakeSearch) (*Explorer, *uiLoop, chan SearchStatus) {
	t.Helper()

	e, l := newTestExplorer(t, seedBackend())
	done := make(chan SearchStatus, 16)

	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	return e, l, done
}

func waitSearch(t *testing.T, done chan SearchStatus) SearchStatus {
	t.Helper()

	select {
	case st := <-done:
		return st
	case <-time.After(5 * time.Second):
		t.Fatal("the search never finished")
	}

	return SearchStatus{}
}

func visible(e *Explorer, l *uiLoop, id uint64) bool {
	var v bool

	l.do(func() { v = e.vis == nil || e.vis[id] })

	return v
}

// A result in a dataset that has not loaded, and one in a project that
// is not pinned, appear as nodes the search added, visible even though
// the filter is not a substring of their names. Clearing the filter
// removes them; the pinned project stays.
func TestExplorerSearchPlacesHits(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"ordr": {
			{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "sales", Name: "orders", TableType: catalog.TableTypeTable},
			{Kind: catalog.SearchKindTable, Project: "p9", Dataset: "shop", Name: "order_items", TableType: catalog.TableTypeView},
		},
	}}
	e, l, done := searchExplorer(t, fs)

	l.do(func() { e.SetFilter("ordr") })

	st := waitSearch(t, done)
	if st.Matches != 2 {
		t.Fatalf("matches %d, want 2", st.Matches)
	}

	orders := find(t, e, l, "p1", "sales", "orders")
	items := find(t, e, l, "p9", "shop", "order_items")

	var kinds [2]NodeKind

	l.do(func() {
		kinds[0], kinds[1] = e.info[orders].Kind, e.info[items].Kind
	})

	if kinds != [2]NodeKind{KindTable, KindView} {
		t.Fatalf("kinds %v, want table and view", kinds)
	}

	if !visible(e, l, orders) || !visible(e, l, items) {
		t.Fatal("results the substring filter misses must stay visible")
	}

	var added, pinnedAdded bool

	p1 := find(t, e, l, "p1", "", "")

	l.do(func() {
		added = e.IsSearchResult(items)
		pinnedAdded = e.IsSearchResult(p1)
	})

	if !added || pinnedAdded {
		t.Fatalf("added: result %v (want true), pinned project %v (want false)", added, pinnedAdded)
	}

	l.do(func() { e.SetFilter("") })

	var projects []string

	l.do(func() { projects = e.pinnedProjects() })

	if p9 := present(e, l, "p9", "", ""); p9 || len(projects) != 1 || projects[0] != "p1" {
		t.Fatalf("after clearing the filter: p9 still there %v, projects %v", p9, projects)
	}

	if present(e, l, "p1", "sales", "") {
		t.Fatal("after clearing the filter: the added dataset is still there")
	}

	// p1 held a result, so it was searched; now it loads its real listing.
	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))

	if !present(e, l, "p1", "d1", "") || !present(e, l, "p1", "d2", "") {
		t.Fatal("p1 did not load its datasets after the filter cleared")
	}
}

// present reports whether the tree has the node.
func present(e *Explorer, l *uiLoop, project, dataset, name string) bool {
	var ok bool

	l.do(func() { _, ok = e.Find(project, dataset, name) })

	return ok
}

// A result inside a loaded dataset reuses the real node. A dataset that
// holds placed results opens without loading (the filter unfolds it);
// picking a result asks the index to list its dataset, and refreshing
// the dataset replaces the placed result with the real listing.
func TestExplorerSearchReusesAndReplaces(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"t1": {{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d1", Name: "t1", TableType: catalog.TableTypeTable}},
		"zz": {{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d2", Name: "zz", TableType: catalog.TableTypeTable}},
	}}
	e, l, done := searchExplorer(t, fs)

	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))
	expandAndWait(t, e, l, find(t, e, l, "p1", "d1", ""))

	loaded := find(t, e, l, "p1", "d1", "t1")

	l.do(func() { e.SetFilter("t1") })
	waitSearch(t, done)

	if id := find(t, e, l, "p1", "d1", "t1"); id != loaded {
		t.Fatalf("the result made a second t1 node (%d, loaded %d)", id, loaded)
	}

	// d2 is listed but not loaded: its result is added under it.
	l.do(func() { e.SetFilter("zz") })
	waitSearch(t, done)

	d2 := find(t, e, l, "p1", "d2", "")
	zz := find(t, e, l, "p1", "d2", "zz")

	var isAdded bool

	l.do(func() { isAdded = e.IsSearchResult(zz) })

	if !isAdded {
		t.Fatal("zz should be an added node")
	}

	var opened bool

	l.do(func() {
		e.Expand(d2)
		opened = e.Loaded(d2) && !e.Loading(d2)
	})

	if !opened || !present(e, l, "p1", "d2", "zz") {
		t.Fatalf("opening the searched d2: opened %v, zz kept %v; want both", opened, present(e, l, "p1", "d2", "zz"))
	}

	l.do(func() { e.NoteSelected(zz) })
	l.do(func() { e.Refresh(d2) })

	deadline := time.Now().Add(5 * time.Second)
	for present(e, l, "p1", "d2", "zz") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if present(e, l, "p1", "d2", "zz") {
		t.Fatal("refreshing d2 kept the placed zz, which its listing lacks")
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()

	if len(fs.prefetch) != 1 || fs.prefetch[0] != (catalog.IndexScope{Project: "p1", Dataset: "d2"}) {
		t.Fatalf("prefetch %v, want one for p1.d2", fs.prefetch)
	}
}

// A shard group result opens its newest shard; routines and models
// get their kinds.
func TestExplorerSearchShardGroup(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"events": {
			{Kind: catalog.SearchKindShardGroup, Project: "p1", Dataset: "ga", Name: "events_", NewestShard: "events_20261204", ShardCount: 40},
			{Kind: catalog.SearchKindShardGroup, Project: "p1", Dataset: "ga", Name: "broken_"}, // no shard: left out
			{Kind: catalog.SearchKindRoutine, Project: "p1", Dataset: "ga", Name: "events_fn", RoutineType: "SCALAR_FUNCTION"},
		},
	}}
	e, l, done := searchExplorer(t, fs)

	l.do(func() { e.SetFilter("events") })

	if st := waitSearch(t, done); st.Matches != 3 { // the group, the dataset (for broken_) and the routine
		t.Fatalf("matches %d, want 3", st.Matches)
	}

	var info, fn ObjectInfo

	l.do(func() {
		for id, o := range e.info {
			switch o.Name {
			case "events_":
				info = e.info[id]
			case "events_fn":
				fn = e.info[id]
			}
		}
	})

	if info.Kind != KindShardGroup || info.ObjectRef() != (bq.ObjectRef{Project: "p1", Dataset: "ga", Table: "events_20261204"}) {
		t.Fatalf("shard group %+v", info)
	}

	if fn.Kind != KindRoutine {
		t.Fatalf("routine kind %v", fn.Kind)
	}
}

// Filters shorter than two characters never reach the index; typing on
// replaces a running search, whose late result is dropped.
func TestExplorerSearchShortAndSuperseded(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"ab":  {{Kind: catalog.SearchKindProject, Project: "pab"}},
		"abc": {{Kind: catalog.SearchKindProject, Project: "pabc"}},
	}}
	e, l, done := searchExplorer(t, fs)

	l.do(func() {
		e.SetFilter("a")
		e.SetFilter("ab")
		e.SetFilter("abc") // within the typing pause: "ab" never runs
	})
	waitSearch(t, done)

	fs.mu.Lock()
	queries := fmt.Sprint(fs.queries)
	fs.mu.Unlock()

	if queries != "[abc]" {
		t.Fatalf("queries %s, want [abc]", queries)
	}

	if present(e, l, "pab", "", "") {
		t.Fatal("a replaced search placed its results")
	}

	if !present(e, l, "pabc", "", "") {
		t.Fatal("the last search's result is missing")
	}
}

// At most searchLimit results are placed, however many the index
// returns; the control just under the limit places them all.
func TestExplorerSearchLimit(t *testing.T) {
	hits := func(n int) []catalog.SearchHit {
		out := make([]catalog.SearchHit, n)
		for i := range out {
			out[i] = catalog.SearchHit{Kind: catalog.SearchKindProject, Project: fmt.Sprintf("p-%03d", i)}
		}

		return out
	}

	for _, tc := range []struct{ n, want int }{{searchLimit - 1, searchLimit - 1}, {searchLimit + 25, searchLimit}} {
		fs := &fakeSearch{hits: map[string][]catalog.SearchHit{"p-": hits(tc.n)}}
		e, l, done := searchExplorer(t, fs)

		l.do(func() { e.SetFilter("p-") })

		if st := waitSearch(t, done); st.Matches != tc.want {
			t.Errorf("%d results: %d placed, want %d", tc.n, st.Matches, tc.want)
		}
	}
}

// A search error is reported with what the search found.
func TestExplorerSearchError(t *testing.T) {
	fs := &fakeSearch{
		hits:      map[string][]catalog.SearchHit{"xy": {{Kind: catalog.SearchKindProject, Project: "pxy"}}},
		remoteErr: context.DeadlineExceeded,
	}
	e, l, done := searchExplorer(t, fs)

	l.do(func() { e.SetFilter("xy") })

	if st := waitSearch(t, done); st.Err == nil || st.Matches != 1 {
		t.Fatalf("status %+v, want the error and 1 match", st)
	}
}

func TestSearchStatusText(t *testing.T) {
	cov := catalog.IndexCoverage{KnownDatasets: 40, IndexedDatasets: 12}

	for _, tc := range []struct {
		st    SearchStatus
		text  string
		level StatusLevel
	}{
		{SearchStatus{}, "", StatusInfo},
		{SearchStatus{Active: true, Phase: catalog.SearchPhaseRemote}, "Searching the catalog…", StatusInfo},
		{SearchStatus{Active: true, Phase: catalog.SearchPhaseDone, Matches: 1, Coverage: cov}, "1 catalog result (12 of 40 datasets indexed)", StatusInfo},
		{SearchStatus{Active: true, Phase: catalog.SearchPhaseDone, Matches: 7}, "7 catalog results", StatusInfo},
		{SearchStatus{Active: true, Phase: catalog.SearchPhaseDone, Coverage: cov}, "No catalog results (12 of 40 datasets indexed)", StatusInfo},
		{SearchStatus{Active: true, Phase: catalog.SearchPhaseDone, Matches: 2, Err: context.DeadlineExceeded}, "Catalog search stopped after 2 results: context deadline exceeded", StatusWarning},
		{SearchStatus{Active: true, Phase: catalog.SearchPhaseDone, Matches: 2, Err: context.Canceled}, "2 catalog results", StatusInfo},
	} {
		text, level := SearchStatusText(tc.st)
		if text != tc.text || level != tc.level {
			t.Errorf("%+v: got %q (%v), want %q (%v)", tc.st, text, level, tc.text, tc.level)
		}
	}
}

func TestRevealUnloadedCatalogHitPreservesProjectListing(t *testing.T) {
	e, l, _ := searchExplorer(t, &fakeSearch{})
	hit := catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d1", Name: "t1"}
	l.do(func() {
		info, ok := e.RevealCatalogHit(hit)
		if !ok || info.Name != hit.Name || info.ID != 0 {
			t.Errorf("unloaded object = %+v, %v", info, ok)
		}
	})
	project := find(t, e, l, "p1", "", "")
	expandAndWait(t, e, l, project)
	if !present(e, l, "p1", "d2", "") {
		t.Fatal("unfiltered expansion lost the sibling dataset")
	}
	dataset := find(t, e, l, "p1", "d1", "")
	expandAndWait(t, e, l, dataset)
	l.do(func() {
		info, ok := e.RevealCatalogHit(hit)
		if !ok || info.ID == 0 {
			t.Errorf("loaded object = %+v, %v", info, ok)
		}
	})
}

// TestExplorerLoadKeepsSearchHits: a project load that finishes under an
// active search places the search's hits again and leaves no entries of
// the cleared nodes in the explorer's maps.
func TestExplorerLoadKeepsSearchHits(t *testing.T) {
	gate := &gatedExplorerBackend{
		Backend:   seedBackend(),
		dsStarted: make(chan struct{}, 1),
		dsRelease: make(chan struct{}),
	}
	l := newUILoop(t)
	e := NewExplorer(gate, l.post, l.changed)
	t.Cleanup(e.Close)

	done := make(chan SearchStatus, 16)
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"ordr": {
			// "ordr" is not a substring of "orders": only the catalog hit keeps it visible.
			// d2 is in p1's listing and stays unloaded, so the hit is placed again after the load
			// (a dataset the listing lacks would not be: TestExplorerSearchHitsStayOutOfLoadedListings).
			{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d2", Name: "orders", TableType: catalog.TableTypeTable},
		},
	}}

	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	p1 := find(t, e, l, "p1", "", "")
	// Start async loadProject(p1).
	l.do(func() { e.Expand(p1) })
	<-gate.dsStarted

	// While loadProject(p1) is in flight, user searches "ordr"; catalog search places p1.sales.orders.
	l.do(func() { e.SetFilter("ordr") })
	if st := waitSearch(t, done); st.Matches != 1 {
		t.Fatalf("matches = %d, want 1", st.Matches)
	}
	_ = find(t, e, l, "p1", "d2", "orders")

	// Now loadProject(p1) finishes and applies on UI loop.
	close(gate.dsRelease)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		l.do(func() { ok = e.Loaded(p1) })
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	var foundAfterLoad bool
	l.do(func() { _, foundAfterLoad = e.Find("p1", "d2", "orders") })
	if !foundAfterLoad {
		t.Errorf("active catalog search hit p1.d2.orders vanished when in-flight loadProject(p1) completed while filter %q remained active", "ordr")
	}

	// Clearing the filter leaves no entry of a removed node in the explorer's maps.
	var orphanInfo, orphanAdded, orphanHolders int
	l.do(func() {
		e.SetFilter("")
		for id := range e.info {
			if _, ok := e.tree.Node(id); !ok {
				orphanInfo++
			}
		}
		orphanAdded = len(e.search.added)
		orphanHolders = len(e.search.holders)
	})
	if orphanInfo > 0 || orphanAdded > 0 || orphanHolders > 0 {
		t.Errorf("leaked Explorer maps after SetFilter(\"\"): orphan e.info=%d, e.search.added=%d, e.search.holders=%d (all want 0)",
			orphanInfo, orphanAdded, orphanHolders)
	}
}

// TestExplorerShardSearchHits: a search for a shard of a loaded dataset
// finds it inside its group without a duplicate table node, and a shard
// group hit in an unloaded dataset expands to its shards.
func TestExplorerShardSearchHits(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"ga_sessions_20170801": {
			{
				Kind:      catalog.SearchKindTable,
				Project:   "bigquery-public-data",
				Dataset:   "google_analytics_sample",
				Name:      "ga_sessions_20170801",
				TableType: catalog.TableTypeTable,
			},
		},
		"sessgrp": {
			{
				Kind:        catalog.SearchKindShardGroup,
				Project:     "bigquery-public-data",
				Dataset:     "unloaded_ds",
				Name:        "events_",
				NewestShard: "events_20260503",
				ShardCount:  3,
			},
		},
	}}

	e, l := newTestExplorer(t, &FakeBackend{})
	done := make(chan SearchStatus, 16)
	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"bigquery-public-data"})
	})

	// Part (b): Unloaded dataset shard-group hit reports Expandable==true but Expand does nothing.
	l.do(func() { e.SetFilter("sessgrp") })
	waitSearch(t, done)
	grpHit := find(t, e, l, "bigquery-public-data", "unloaded_ds", "events_")

	var expandableBefore, expandableAfter bool
	var childCountAfter int
	l.do(func() {
		expandableBefore = e.Expandable(grpHit)
		e.Expand(grpHit)
		expandableAfter = e.Expandable(grpHit)
		childCountAfter = len(e.Children(grpHit))
	})
	if expandableBefore && childCountAfter == 0 {
		t.Errorf("unloaded shard-group search hit has Expandable=%v (after Expand=%v) with %d children: broken empty disclosure triangle",
			expandableBefore, expandableAfter, childCountAfter)
	}

	// Part (a): Expand project + google_analytics_sample, then filter by "ga_sessions_20170801".
	l.do(func() { e.SetFilter("") })
	pub := find(t, e, l, "bigquery-public-data", "", "")
	expandAndWait(t, e, l, pub)
	ga := find(t, e, l, "bigquery-public-data", "google_analytics_sample", "")
	expandAndWait(t, e, l, ga)

	l.do(func() { e.SetFilter("ga_sessions_20170801") })
	waitSearch(t, done)

	var matchingNodes []string
	l.do(func() {
		for _, dsChild := range e.Children(ga) {
			n, _ := e.Tree().Node(dsChild)
			if n.Title == "ga_sessions_20170801" {
				matchingNodes = append(matchingNodes, "dataset-direct:"+n.Title)
			}
			for _, grand := range e.Children(dsChild) {
				gn, _ := e.Tree().Node(grand)
				if gn.Title == "ga_sessions_20170801" {
					matchingNodes = append(matchingNodes, "inside-group("+n.Title+"):"+gn.Title)
				}
			}
		}
	})
	if len(matchingNodes) > 1 {
		t.Errorf("duplicate concrete shard nodes under loaded dataset: %v (want 1 canonical node)", matchingNodes)
	}
}
