package picker

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
)

var catNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func catAgo(d time.Duration) time.Time { return catNow.Add(-d) }

const catDay = 24 * time.Hour

// windowStore is a real catalog store (no BigQuery) in a temporary cache.
func windowStore(t *testing.T) *catalog.Store {
	t.Helper()
	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// windowSession is a Telescope session at catNow over cs and snap.
func windowSession(t *testing.T, cs *catalog.Store, snap app.ExplorerSnapshot) func(prompt string, mode Mode) Update {
	t.Helper()
	updates := make(chan Update, 64)
	opts := Options{Explorer: snap, Now: func() time.Time { return catNow }}
	if cs != nil {
		opts.Catalog = cs
	}
	s := New(opts, func(u Update) { updates <- u })
	s.liveDelay = 0
	t.Cleanup(func() { s.Close(); <-s.Done() })
	return func(prompt string, mode Mode) Update {
		t.Helper()
		return runSessionSearch(t, s, updates, Request{Prompt: prompt, Mode: mode, Sources: Catalog})
	}
}

func catalogNames(u Update) []string {
	var out []string
	for _, h := range u.Hits {
		if h.Key.Source == Catalog {
			out = append(out, h.Object.Name)
		}
	}
	slices.Sort(out)
	return out
}

// TestTelescopeCatalogWindowByModifiedTime lists tables with times through
// the store and searches them by window alone.
func TestTelescopeCatalogWindowByModifiedTime(t *testing.T) {
	cs := windowStore(t)
	cs.PutProjects([]catalog.ProjectSummary{{ID: "p"}})
	cs.PutDatasetList("p", []catalog.DatasetSummary{{Ref: catalog.DatasetRef{Project: "p", Dataset: "d"}}})
	ref := func(name string) catalog.TableRef { return catalog.TableRef{Project: "p", Dataset: "d", Table: name} }
	cs.PutTableList("p", "d", []catalog.TableSummary{
		{Ref: ref("t_mod"), Type: catalog.TableTypeTable, CreationTime: catAgo(400 * catDay), ModifiedTime: catAgo(2 * time.Hour)},
		{Ref: ref("t_old"), Type: catalog.TableTypeTable, CreationTime: catAgo(400 * catDay)},
		{Ref: ref("t_none"), Type: catalog.TableTypeTable},
	})
	search := windowSession(t, cs, app.ExplorerSnapshot{})

	// Only the modification time can place t_mod in the last day; t_old,
	// created as long ago, is the null control.
	if got := catalogNames(search("past:1d", All)); !slices.Equal(got, []string{"t_mod"}) {
		t.Errorf("past:1d = %v, want [t_mod]", got)
	}

	// Negative control: a window neither time is in.
	if got := catalogNames(search("between:3d-2d", All)); len(got) != 0 {
		t.Errorf("between:3d-2d = %v, want none", got)
	}

	// A table with no time is found by name, dropped by a window, and
	// kept by a hide window.
	if got := catalogNames(search("t_none", All)); !slices.Contains(got, "t_none") {
		t.Errorf("t_none = %v", got)
	}
	if got := catalogNames(search("t_none past:400d", All)); slices.Contains(got, "t_none") {
		t.Errorf("t_none past:400d = %v, want it dropped", got)
	}
	if got := catalogNames(search("t_none -between:3d-1d", All)); !slices.Contains(got, "t_none") {
		t.Errorf("t_none -between:3d-1d = %v, want it kept", got)
	}

	// Projects have no times: a window drops them.
	for _, h := range search("past:400d", All).Hits {
		if h.Object.Kind == catalog.SearchKindProject {
			t.Errorf("past:400d listed project %s", h.Object.Project)
		}
	}
}

// TestTelescopeLiveRequestCarriesWindow checks what the live catalog
// search receives.
func TestTelescopeLiveRequestCarriesWindow(t *testing.T) {
	live := &fakeCatalogSearch{}
	search := windowSession(t, nil, app.ExplorerSnapshot{CatalogSearch: live})
	search("between:30d-15d orders", All)

	live.mu.Lock()
	reqs := slices.Clone(live.reqs)
	live.mu.Unlock()

	if len(reqs) == 0 {
		t.Fatal("no live request")
	}
	for _, r := range reqs {
		w := r.Predicate.Window
		if !w.Since.Equal(catAgo(30*catDay)) || !w.Until.Equal(catAgo(15*catDay)) {
			t.Errorf("live window = %+v", w)
		}
	}
}

// TestTelescopeExplorerObjectsPerObjectWindow checks that loaded Explorer
// objects pass a window on their own times, a container's text match
// notwithstanding.
func TestTelescopeExplorerObjectsPerObjectWindow(t *testing.T) {
	entry := func(kind app.NodeKind, dataset, name string, created time.Time) app.ExplorerEntry {
		return app.ExplorerEntry{Info: app.ObjectInfo{Kind: kind, Project: "p", Dataset: dataset, Name: name, TableType: "TABLE", Created: created}}
	}
	snap := app.ExplorerSnapshot{Objects: []app.ExplorerEntry{
		entry(app.KindDataset, "sales", "", time.Time{}),
		entry(app.KindTable, "sales", "recent", catAgo(20*catDay)),
		entry(app.KindTable, "sales", "older", catAgo(40*catDay)),
	}}
	search := windowSession(t, nil, snap)

	if got := catalogNames(search("between:30d-15d", All)); !slices.Equal(got, []string{"recent"}) {
		t.Errorf("between:30d-15d = %v, want [recent]", got)
	}
	if got := catalogNames(search("ds:sales between:30d-15d", All)); !slices.Equal(got, []string{"recent"}) {
		t.Errorf("ds:sales between:30d-15d = %v, want [recent]", got)
	}
	// Control: without the window the dataset's text match shows all.
	if got := catalogNames(search("ds:sales", All)); !slices.Equal(got, []string{"older", "recent", "sales"}) {
		t.Errorf("ds:sales = %v", got)
	}
}

// TestTelescopeGrepMetadataWindow checks Grep Metadata on each table's
// own tables.get times.
func TestTelescopeGrepMetadataWindow(t *testing.T) {
	cs := windowStore(t)
	cs.PutTable(&catalog.TableMeta{
		Ref:              catalog.TableRef{Project: "p", Dataset: "d", Table: "ledger"},
		Type:             catalog.TableTypeTable,
		CreationTime:     catalog.FlexInt64(catAgo(400 * catDay).UnixMilli()),
		LastModifiedTime: catalog.FlexInt64(catAgo(2 * time.Hour).UnixMilli()),
		Schema:           []catalog.ColumnMeta{{Name: "amount", Type: "NUMERIC"}},
	})
	search := windowSession(t, cs, app.ExplorerSnapshot{})

	if got := catalogNames(search("amount past:1d", All)); !slices.Equal(got, []string{"ledger"}) {
		t.Errorf("amount past:1d = %v, want [ledger]", got)
	}
	if got := catalogNames(search("amount between:3d-2d", All)); len(got) != 0 {
		t.Errorf("amount between:3d-2d = %v, want none", got)
	}
}

// TestSessionRefreshTimesOncePerSession checks the open-time refresh: once
// per session, never per search, cancelled by Close.
func TestSessionRefreshTimesOncePerSession(t *testing.T) {
	var (
		calls = make(chan context.Context, 4)
		n     int
	)
	updates := make(chan Update, 64)
	s := New(Options{
		Now:          func() time.Time { return catNow },
		RefreshTimes: func(ctx context.Context) { calls <- ctx; <-ctx.Done() },
	}, func(u Update) { updates <- u })

	var got context.Context
	select {
	case got = <-calls:
		n++
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshTimes was not called")
	}

	for range 10 {
		runSessionSearch(t, s, updates, Request{Prompt: "past:1d x", Mode: All, Sources: Catalog | Queries})
	}
	select {
	case <-calls:
		n++
	default:
	}
	if n != 1 {
		t.Errorf("RefreshTimes ran %d times, want 1", n)
	}

	s.Close()
	select {
	case <-got.Done():
	case <-time.After(2 * time.Second):
		t.Error("Close did not cancel the refresh")
	}
	<-s.Done()

	// Negative control: no hook, no call, no panic.
	s2 := New(Options{}, func(Update) {})
	s2.Close()
	<-s2.Done()
}

// TestTelescopeHideWindowOnExplorerTimes checks that a catalog hit without
// times takes the loaded Explorer object's times before a -between: window
// decides, so Telescope hides what the Explorer hides.
func TestTelescopeHideWindowOnExplorerTimes(t *testing.T) {
	hit := catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "sales", Name: "t_recent", TableType: catalog.TableTypeTable}
	loaded := app.ExplorerEntry{Info: app.ObjectInfo{
		Kind: app.KindTable, Project: "p", Dataset: "sales", Name: "t_recent", TableType: "TABLE", Created: catAgo(20 * catDay),
	}}

	for _, tc := range []struct {
		name    string
		objects []app.ExplorerEntry
		prompt  string
		want    bool
	}{
		{"hidden on the Explorer's time", []app.ExplorerEntry{loaded}, "t_recent -between:25d-15d", false},
		{"control: outside the hide window", []app.ExplorerEntry{loaded}, "t_recent -between:15d-10d", true},
		{"control: no loaded object, no time", nil, "t_recent -between:25d-15d", true},
	} {
		live := &fakeCatalogSearch{local: map[string][]catalog.SearchHit{"t_recent": {hit}}}
		search := windowSession(t, nil, app.ExplorerSnapshot{CatalogSearch: live, Objects: tc.objects})

		if got := slices.Contains(catalogNames(search(tc.prompt, All)), "t_recent"); got != tc.want {
			t.Errorf("%s: t_recent shown = %v, want %v", tc.name, got, tc.want)
		}
	}
}
