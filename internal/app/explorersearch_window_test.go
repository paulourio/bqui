package app

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

var windowNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func windowAgo(d time.Duration) time.Time { return windowNow.Add(-d) }

const windowDay = 24 * time.Hour

// windowExplorer is an explorer at windowNow over one dataset p1.d1 whose
// tables were created 20 days ago (t_recent), 40 days ago (t_old) and at
// an unknown time (t_none), loaded and expanded.
func windowExplorer(t *testing.T, fs *fakeSearch) (*Explorer, *uiLoop, chan SearchStatus, uint64) {
	t.Helper()

	be := &truncBackend{
		// d9 is listed but never opened: hits are placed in it.
		datasets: []bq.Dataset{
			{Ref: bq.DatasetRef{Project: "p1", Dataset: "d1"}, Location: "US"},
			{Ref: bq.DatasetRef{Project: "p1", Dataset: "d9"}, Location: "US"},
		},
		tables: []bq.TableEntry{
			{Ref: bq.TableRef{Project: "p1", Dataset: "d1", Table: "t_recent"}, Type: "TABLE", CreationTime: windowAgo(20 * windowDay).UnixMilli()},
			{Ref: bq.TableRef{Project: "p1", Dataset: "d1", Table: "t_old"}, Type: "TABLE", CreationTime: windowAgo(40 * windowDay).UnixMilli()},
			{Ref: bq.TableRef{Project: "p1", Dataset: "d1", Table: "t_none"}, Type: "TABLE"},
		},
	}
	e, l := newTestExplorer(t, be)
	done := make(chan SearchStatus, 16)

	l.do(func() {
		e.now = func() time.Time { return windowNow }
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))
	d1 := find(t, e, l, "p1", "d1", "")
	expandAndWait(t, e, l, d1)

	return e, l, done, d1
}

func (f *fakeSearch) requests() []catalog.SearchRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.reqs)
}

func tableHit(dataset, name string, created, modified time.Time) catalog.SearchHit {
	return catalog.SearchHit{
		Kind: catalog.SearchKindTable, Project: "p1", Dataset: dataset, Name: name,
		TableType: catalog.TableTypeTable, CreationTime: created, ModifiedTime: modified,
	}
}

// TestExplorerSearchSendsWindow checks the request: the window resolved at
// the explorer's clock, and a cache-only search when the window is all the
// filter names.
func TestExplorerSearchSendsWindow(t *testing.T) {
	fs := &fakeSearch{}
	e, l, done, _ := windowExplorer(t, fs)

	l.do(func() { e.SetFilter("between:30d-15d orders") })
	waitSearch(t, done)

	reqs := fs.requests()
	want := catalog.TimeWindow{Since: windowAgo(30 * windowDay), Until: windowAgo(15 * windowDay)}

	if len(reqs) != 1 || !reqs[0].Predicate.Window.Since.Equal(want.Since) || !reqs[0].Predicate.Window.Until.Equal(want.Until) {
		t.Fatalf("requests = %+v, want one with window %+v", reqs, want)
	}

	if reqs[0].LocalOnly {
		t.Error("a window with text searched the cache only")
	}

	l.do(func() { e.SetFilter("past:1d") })
	waitSearch(t, done)

	reqs = fs.requests()
	if len(reqs) != 2 || !reqs[1].LocalOnly || !reqs[1].Predicate.Window.Since.Equal(windowAgo(windowDay)) {
		t.Errorf("past:1d request = %+v, want a cache-only one", reqs[len(reqs)-1])
	}

	// A window no time fits searches nothing.
	l.do(func() { e.SetFilter("past:1d between:30d-15d") })
	time.Sleep(2 * searchDelay)

	if n := len(fs.requests()); n != 2 {
		t.Errorf("an empty window started a search: %d requests", n)
	}
}

// TestExplorerWindowFiltersTreeAndHits checks the tree on its own times and
// the hits on theirs, with a hit's modification time merged into the node
// it lands on.
func TestExplorerWindowFiltersTreeAndHits(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{"": {
		// The loaded t_old, modified 20 days ago per the cache.
		tableHit("d1", "t_old", windowAgo(40*windowDay), windowAgo(20*windowDay)),
		// Unloaded hits: one in the window, one with no times (negative
		// control: bqlang never returns it, and bqui drops it too).
		tableHit("d9", "x_timed", windowAgo(18*windowDay), time.Time{}),
		tableHit("d9", "x_untimed", time.Time{}, time.Time{}),
	}}}
	e, l, done, d1 := windowExplorer(t, fs)

	l.do(func() { e.SetFilter("between:30d-15d") })
	waitSearch(t, done)

	if got := titles(e, l, d1); !slices.Equal(got, []string{"t_old", "t_recent"}) {
		t.Errorf("d1 shows %v, want t_old and t_recent", got)
	}

	old := find(t, e, l, "p1", "d1", "t_old")

	var info ObjectInfo

	l.do(func() { info, _ = e.Info(old) })

	if !info.Modified.Equal(windowAgo(20*windowDay)) || !info.Created.Equal(windowAgo(40*windowDay)) {
		t.Errorf("t_old info times = %v / %v, want the listing's creation and the hit's modification", info.Created, info.Modified)
	}

	d9 := find(t, e, l, "p1", "d9", "")
	if got := titles(e, l, d9); !slices.Equal(got, []string{"x_timed"}) {
		t.Errorf("d9 shows %v, want x_timed only", got)
	}

	// Control: without the window every table shows.
	l.do(func() { e.SetFilter("t_") })
	waitSearch(t, done)

	if got := titles(e, l, d1); len(got) != 3 {
		t.Errorf("t_ shows %v under d1, want all three", got)
	}
}

// TestExplorerHideWindowKeepsUntimedHits checks -between: on hits: a hit
// whose creation time is in it is dropped, one without times stays.
func TestExplorerHideWindowKeepsUntimedHits(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{"orders": {
		tableHit("d9", "orders_new", windowAgo(2*windowDay), time.Time{}),
		tableHit("d9", "orders_plain", time.Time{}, time.Time{}),
	}}}
	e, l, done, _ := windowExplorer(t, fs)

	l.do(func() { e.SetFilter("-between:3d-1d orders") })
	waitSearch(t, done)

	d9 := find(t, e, l, "p1", "d9", "")
	if got := titles(e, l, d9); !slices.Equal(got, []string{"orders_plain"}) {
		t.Errorf("d9 shows %v, want orders_plain only", got)
	}
}

func TestDatasetEntriesCarryListTimes(t *testing.T) {
	ms := func(d time.Duration) int64 { return windowAgo(d).UnixMilli() }
	ref := func(name string) bq.TableRef { return bq.TableRef{Project: "p", Dataset: "d", Table: name} }
	entries := buildDatasetEntries(ObjectInfo{Project: "p", Dataset: "d"}, datasetListing{
		tables: []bq.TableEntry{
			{Ref: ref("ev_20240101"), Type: "TABLE", CreationTime: ms(30 * windowDay)},
			{Ref: ref("ev_20240102"), Type: "TABLE", CreationTime: ms(10 * windowDay)},
			{Ref: ref("plain"), Type: "TABLE"},
		},
		routines: []*bigquery.Routine{{
			RoutineReference: &bigquery.RoutineReference{RoutineId: "r"},
			CreationTime:     ms(5 * windowDay), LastModifiedTime: ms(windowDay),
		}},
		models: []*bigquery.Model{{ModelReference: &bigquery.ModelReference{ModelId: "m"}}},
	})

	got := make(map[string]ObjectInfo)
	for _, en := range entries {
		got[en.info.Name] = en.info
	}

	if !got["ev_"].Created.Equal(windowAgo(10 * windowDay).Truncate(time.Millisecond)) {
		t.Errorf("shard group created %v, want its newest member's", got["ev_"].Created)
	}

	if !got["plain"].Created.IsZero() || !got["m"].Created.IsZero() || !got["m"].Modified.IsZero() {
		t.Errorf("unknown times became %+v / %+v", got["plain"], got["m"])
	}

	if r := got["r"]; !r.Created.Equal(windowAgo(5*windowDay)) || !r.Modified.Equal(windowAgo(windowDay)) {
		t.Errorf("routine times = %v / %v", r.Created, r.Modified)
	}
}

func TestMergeTimes(t *testing.T) {
	a, b, c := windowAgo(3*windowDay), windowAgo(2*windowDay), windowAgo(windowDay)

	got := mergeTimes(ObjectInfo{Created: a, Modified: b}, c, c)
	if !got.Created.Equal(a) || !got.Modified.Equal(c) {
		t.Errorf("merge into known times = %v %v", got.Created, got.Modified)
	}

	got = mergeTimes(ObjectInfo{Modified: c}, a, b)
	if !got.Created.Equal(a) || !got.Modified.Equal(c) {
		t.Errorf("merge keeps the later modification: %v %v", got.Created, got.Modified)
	}
}

// TestExplorerHideWindowOnMergedTimes checks a hit without times that
// lands on a loaded node whose listing time a -between: window hides: the
// node stays hidden, as the tree and the sidebar hide it.
func TestExplorerHideWindowOnMergedTimes(t *testing.T) {
	for _, hit := range []bool{true, false} {
		fs := &fakeSearch{}
		if hit {
			fs.hits = map[string][]catalog.SearchHit{"t_recent": {tableHit("d1", "t_recent", time.Time{}, time.Time{})}}
		}

		e, l, done, d1 := windowExplorer(t, fs)

		l.do(func() { e.SetFilter("-between:25d-15d t_recent") })
		waitSearch(t, done)

		if got := titles(e, l, d1); len(got) != 0 {
			t.Errorf("with the hit %v: d1 shows %v, want nothing", hit, got)
		}

		// Control: outside the hide window the table shows.
		l.do(func() { e.SetFilter("-between:15d-10d t_recent") })
		waitSearch(t, done)

		if got := titles(e, l, d1); !slices.Equal(got, []string{"t_recent"}) {
			t.Errorf("with the hit %v: d1 shows %v, want t_recent", hit, got)
		}
	}
}

// TestExplorerWindowResolvesOncePerFilter moves the clock after SetFilter:
// a refilter and a repeated catalog search keep the instant the filter was
// set at, so an object at the window's bound neither drops out of the tree
// nor leaves it out of step with the hits and the sidebar.
func TestExplorerWindowResolvesOncePerFilter(t *testing.T) {
	var (
		mu  sync.Mutex
		now = windowNow
	)

	fs := &fakeSearch{}
	e, l, done, d1 := windowExplorer(t, fs)

	l.do(func() {
		e.now = func() time.Time {
			mu.Lock()
			defer mu.Unlock()

			return now
		}
		// t_recent was created exactly 20 days before windowNow.
		e.SetFilter("past:20d")
	})
	waitSearch(t, done)

	if got := titles(e, l, d1); !slices.Equal(got, []string{"t_recent"}) {
		t.Fatalf("at the bound: d1 shows %v", got)
	}

	mu.Lock()
	now = now.Add(time.Hour)
	mu.Unlock()

	l.do(func() {
		e.SetStarred(nil) // a refilter
		e.RefreshSearch()
	})
	waitSearch(t, done)

	if got := titles(e, l, d1); !slices.Equal(got, []string{"t_recent"}) {
		t.Errorf("an hour later, without a new filter: d1 shows %v", got)
	}

	if reqs := fs.requests(); !reqs[len(reqs)-1].Predicate.Window.Since.Equal(windowAgo(20 * windowDay)) {
		t.Errorf("the repeated search resolved the window again: %+v", reqs[len(reqs)-1].Predicate.Window)
	}

	// Control: setting the filter again resolves at the new instant.
	l.do(func() { e.SetFilter("past:20d") })
	waitSearch(t, done)

	if got := titles(e, l, d1); len(got) != 0 {
		t.Errorf("a new filter an hour later: d1 shows %v", got)
	}
}
