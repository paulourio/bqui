package picker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

type explorerTestBackend struct {
	app.FakeBackend
	datasets map[string][]bq.Dataset
	tables   map[string][]bq.TableEntry
	routines map[string][]*bigquery.Routine
	models   map[string][]*bigquery.Model
}

func (b *explorerTestBackend) ListDatasets(_ context.Context, project string, _ bool) ([]bq.Dataset, error) {
	return b.datasets[project], nil
}

func (b *explorerTestBackend) ListTables(_ context.Context, ds bq.DatasetRef) ([]bq.TableEntry, error) {
	return b.tables[ds.Project+"."+ds.Dataset], nil
}

func (b *explorerTestBackend) ListRoutines(_ context.Context, ds bq.DatasetRef) ([]*bigquery.Routine, error) {
	return b.routines[ds.Project+"."+ds.Dataset], nil
}

func (b *explorerTestBackend) ListModels(_ context.Context, ds bq.DatasetRef) ([]*bigquery.Model, error) {
	return b.models[ds.Project+"."+ds.Dataset], nil
}

type fakeCatalogSearch struct {
	mu      sync.Mutex
	reqs    []catalog.SearchRequest
	local   map[string][]catalog.SearchHit
	remote  map[string][]catalog.SearchHit
	waitCh  chan struct{}
	wantErr error
}

func (f *fakeCatalogSearch) Search(ctx context.Context, req catalog.SearchRequest, onUpdate func(catalog.SearchUpdate)) catalog.SearchUpdate {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	local := slices.Clone(f.local[req.Query])
	remote := slices.Clone(f.remote[req.Query])
	wait := f.waitCh
	wantErr := f.wantErr
	f.mu.Unlock()

	if len(local) > 0 && onUpdate != nil {
		onUpdate(catalog.SearchUpdate{Phase: catalog.SearchPhaseLocal, Hits: local})
	}
	if wait != nil {
		select {
		case <-ctx.Done():
			return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone, Err: ctx.Err()}
		case <-wait:
		}
	}
	local = append(local, remote...)
	return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone, Hits: local, Err: wantErr}
}

func (f *fakeCatalogSearch) Prefetch(catalog.IndexScope) {}

func loadTestExplorer(t *testing.T, be app.Backend, projects, starred []string, cs app.CatalogSearch) (*app.Explorer, func(func())) {
	t.Helper()
	queue := make(chan func(), 128)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for fn := range queue {
			fn()
		}
	}()
	do := func(fn func()) {
		ack := make(chan struct{})
		queue <- func() {
			fn()
			close(ack)
		}
		<-ack
	}

	e := app.NewExplorer(be, func(fn func()) { queue <- fn }, func(uint64) {})
	t.Cleanup(func() {
		do(e.Close)
		close(queue)
		<-done
	})

	do(func() {
		if cs != nil {
			e.SetCatalogSearch(cs, nil)
		}
		e.SetProjects(projects)
		e.SetStarred(starred)
	})

	expand := func(project, dataset string) {
		t.Helper()
		var id uint64
		do(func() {
			var ok bool
			id, ok = e.Find(project, dataset, "")
			if !ok {
				t.Fatalf("missing explorer node %s.%s", project, dataset)
			}
			e.Expand(id)
		})
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var loaded bool
			do(func() { loaded = e.Loaded(id) && !e.Loading(id) })
			if loaded {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out expanding %s.%s", project, dataset)
	}

	for _, p := range projects {
		expand(p, "")
		var dsNames []string
		do(func() {
			pid, _ := e.Find(p, "", "")
			for _, cid := range e.Children(pid) {
				if info, ok := e.Info(cid); ok && info.Kind == app.KindDataset {
					dsNames = append(dsNames, info.Dataset)
				}
			}
		})
		for _, ds := range dsNames {
			expand(p, ds)
		}
	}

	return e, do
}

func runSessionSearch(t *testing.T, s *Session, updates <-chan Update, r Request) Update {
	t.Helper()
	gen := s.Search(r)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case u := <-updates:
			if u.Generation == gen && u.Done {
				return u
			}
		case <-deadline:
			t.Fatalf("timed out waiting for search %+v", r)
		}
	}
}

func hitFullIDs(hits []Hit) map[string]bool {
	out := make(map[string]bool, len(hits))
	for _, h := range hits {
		if h.Key.Source != Catalog {
			continue
		}
		switch h.Key.Kind {
		case catalog.SearchKindProject:
			out[h.Key.Project] = true
		case catalog.SearchKindDataset:
			out[h.Key.Project+"."+h.Key.Dataset] = true
		case catalog.SearchKindTable, catalog.SearchKindShardGroup, catalog.SearchKindRoutine, catalog.SearchKindModel:
			out[h.Key.Project+"."+h.Key.Dataset+"."+h.Key.Name] = true
		}
	}
	return out
}

func TestTelescopeSupersetOfExplorerLoadedTree(t *testing.T) {
	ago := func(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }
	be := &explorerTestBackend{
		datasets: map[string][]bq.Dataset{
			"proj-alpha": {
				{Ref: bq.DatasetRef{Project: "proj-alpha", Dataset: "sales"}, Location: "US"},
				{Ref: bq.DatasetRef{Project: "proj-alpha", Dataset: "marketing"}, Location: "EU"},
			},
			"proj-staging": {
				{Ref: bq.DatasetRef{Project: "proj-staging", Dataset: "core"}, Location: "US"},
			},
		},
		tables: map[string][]bq.TableEntry{
			"proj-alpha.sales": {
				{Ref: bq.TableRef{Project: "proj-alpha", Dataset: "sales", Table: "daily_orders"}, Type: "TABLE", Partitioned: true, CreationTime: ago(2 * time.Hour)},
				{Ref: bq.TableRef{Project: "proj-alpha", Dataset: "sales", Table: "daily_orders_v"}, Type: "VIEW"},
				{Ref: bq.TableRef{Project: "proj-alpha", Dataset: "sales", Table: "staging_orders"}, Type: "TABLE", CreationTime: ago(20 * 24 * time.Hour)},
				{Ref: bq.TableRef{Project: "proj-alpha", Dataset: "sales", Table: "events_20250101"}, Type: "TABLE"},
				{Ref: bq.TableRef{Project: "proj-alpha", Dataset: "sales", Table: "events_20250102"}, Type: "TABLE"},
				{Ref: bq.TableRef{Project: "proj-alpha", Dataset: "sales", Table: "events_20250103"}, Type: "TABLE"},
			},
			"proj-alpha.marketing": {
				{Ref: bq.TableRef{Project: "proj-alpha", Dataset: "marketing", Table: "campaigns"}, Type: "TABLE", Labels: map[string]string{"team": "mkt"}, CreationTime: ago(40 * 24 * time.Hour)},
			},
			"proj-staging.core": {
				{Ref: bq.TableRef{Project: "proj-staging", Dataset: "core", Table: "orders"}, Type: "TABLE"},
			},
		},
		routines: map[string][]*bigquery.Routine{
			"proj-alpha.sales": {
				{RoutineReference: &bigquery.RoutineReference{RoutineId: "calc_tax"}, RoutineType: "SCALAR_FUNCTION"},
			},
		},
		models: map[string][]*bigquery.Model{
			"proj-alpha.sales": {
				{ModelReference: &bigquery.ModelReference{ModelId: "churn_pred"}, ModelType: "LINEAR_REG"},
			},
		},
	}

	live := &fakeCatalogSearch{
		remote: map[string][]catalog.SearchHit{
			"remote_orders": {
				{Kind: catalog.SearchKindTable, Project: "proj-remote", Dataset: "live_ds", Name: "remote_orders", TableType: catalog.TableTypeTable},
			},
			"daily": {
				{Kind: catalog.SearchKindTable, Project: "proj-remote", Dataset: "live_ds", Name: "daily_live", TableType: catalog.TableTypeTable},
			},
		},
	}

	e, do := loadTestExplorer(t, be, []string{"proj-alpha", "proj-staging"}, []string{"proj-alpha.sales"}, live)
	var snap app.ExplorerSnapshot
	do(func() { snap = e.SearchSnapshot() })

	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	cs.PutTable(&catalog.TableMeta{
		Ref:  catalog.TableRef{Project: "proj-gamma", Dataset: "archive", Table: "daily_orders_archive"},
		Type: catalog.TableTypeTable,
	})

	updates := make(chan Update, 64)
	s := New(Options{Catalog: cs, Explorer: snap}, func(u Update) { updates <- u })
	s.liveDelay = 0
	t.Cleanup(func() { s.Close(); <-s.Done() })

	tests := []struct {
		prompt      string
		mustInclude []string
		mustExclude []string
	}{
		{
			prompt: "daily",
			mustInclude: []string{
				"proj-alpha.sales.daily_orders",
				"proj-alpha.sales.daily_orders_v",
				"proj-gamma.archive.daily_orders_archive", // superset: catalog-only
				"proj-remote.live_ds.daily_live",          // superset: live fill
			},
		},
		{
			prompt: "sales",
			mustInclude: []string{
				"proj-alpha.sales",
				"proj-alpha.sales.daily_orders",
				"proj-alpha.sales.calc_tax",
				"proj-alpha.sales.churn_pred",
			},
		},
		{
			prompt:      "l:team=mkt",
			mustInclude: []string{"proj-alpha.marketing.campaigns"},
			mustExclude: []string{"proj-alpha.sales.daily_orders", "proj-alpha.marketing"},
		},
		{
			prompt: "tb:order",
			mustInclude: []string{
				"proj-alpha.sales.daily_orders",
				"proj-alpha.sales.daily_orders_v",
				"proj-alpha.sales.staging_orders",
				"proj-staging.core.orders",
				"proj-gamma.archive.daily_orders_archive",
			},
			mustExclude: []string{"proj-alpha.sales", "proj-alpha.sales.calc_tax"},
		},
		{
			prompt: "ds:sales tb:order",
			mustInclude: []string{
				"proj-alpha.sales.daily_orders",
				"proj-alpha.sales.daily_orders_v",
				"proj-alpha.sales.staging_orders",
			},
			mustExclude: []string{"proj-staging.core.orders", "proj-gamma.archive.daily_orders_archive"},
		},
		{
			prompt: "ds:sales",
			mustInclude: []string{
				"proj-alpha.sales",
				"proj-alpha.sales.daily_orders",
				"proj-alpha.sales.calc_tax",
				"proj-alpha.sales.churn_pred",
			},
			mustExclude: []string{"proj-alpha.marketing", "proj-alpha.marketing.campaigns"},
		},
		{
			prompt: "p:proj-alpha orders",
			mustInclude: []string{
				"proj-alpha.sales.daily_orders",
				"proj-alpha.sales.daily_orders_v",
				"proj-alpha.sales.staging_orders",
			},
			mustExclude: []string{"proj-staging.core.orders"},
		},
		{
			// Negated bare terms exclude matches in name, detail, dataset, or project
			// (matching bqlang/catalog SearchPredicate.Any.MustNot).
			prompt:      "orders -staging",
			mustInclude: []string{"proj-alpha.sales.daily_orders"},
			mustExclude: []string{"proj-alpha.sales.staging_orders", "proj-staging.core.orders"},
		},
		{
			prompt:      "sales daily",
			mustInclude: []string{"proj-alpha.sales.daily_orders", "proj-alpha.sales.daily_orders_v"},
			mustExclude: []string{"proj-alpha.marketing.campaigns"},
		},
		{
			prompt:      "view",
			mustInclude: []string{"proj-alpha.sales.daily_orders_v"},
		},
		{
			prompt:      "z",
			mustExclude: []string{"proj-alpha.sales.daily_orders"},
		},
		{
			prompt:      "q",
			mustExclude: []string{"proj-alpha.sales.daily_orders"},
		},
		{
			// Single-character substring match (Explorer matches anywhere in loaded nodes).
			prompt:      "x",
			mustInclude: []string{"proj-alpha.sales.calc_tax"},
		},
		{
			prompt:      "churn_pred",
			mustInclude: []string{"proj-alpha.sales.churn_pred"},
		},
		{
			prompt:      "events",
			mustInclude: []string{"proj-alpha.sales.events_"},
			mustExclude: []string{"proj-alpha.sales.events_20250101", "proj-alpha.sales.events_20250102"},
		},
		{
			prompt:      "events_20250102",
			mustInclude: []string{"proj-alpha.sales.events_20250102"},
		},
		{
			prompt:      "remote_orders",
			mustInclude: []string{"proj-remote.live_ds.remote_orders"},
		},
		{
			prompt:      "  daily_orders  ",
			mustInclude: []string{"proj-alpha.sales.daily_orders"},
		},
		{
			// The Explorer shows the table created in the last day; the
			// others, and objects without times, drop out.
			prompt:      "past:1d",
			mustInclude: []string{"proj-alpha.sales.daily_orders"},
			mustExclude: []string{
				"proj-alpha.sales.staging_orders", "proj-alpha.marketing.campaigns",
				"proj-alpha.sales", "proj-gamma.archive.daily_orders_archive",
			},
		},
		{
			prompt:      "between:30d-15d",
			mustInclude: []string{"proj-alpha.sales.staging_orders"},
			mustExclude: []string{"proj-alpha.sales.daily_orders", "proj-alpha.marketing.campaigns"},
		},
		{
			prompt:      "orders past:1d",
			mustInclude: []string{"proj-alpha.sales.daily_orders"},
			mustExclude: []string{"proj-alpha.sales.staging_orders", "proj-staging.core.orders"},
		},
	}

	for _, tc := range tests {
		u := runSessionSearch(t, s, updates, Request{Prompt: tc.prompt, Mode: All, Sources: AllSources})
		got := hitFullIDs(u.Hits)
		for _, want := range tc.mustInclude {
			if !got[want] {
				t.Errorf("prompt %q: missing %q (got %v)", tc.prompt, want, got)
			}
		}
		for _, drop := range tc.mustExclude {
			if got[drop] {
				t.Errorf("prompt %q: unexpectedly included %q (got %v)", tc.prompt, drop, got)
			}
		}
	}
}

func TestTelescopePriorityProjectsAndDatasets(t *testing.T) {
	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	// Create more than resultLimit tables matching "metric" in alphabetically
	// earlier unpinned projects, plus one in a pinned project & starred dataset.
	for i := range 120 {
		proj := fmt.Sprintf("aaa-unpinned-%03d", i)
		cs.PutTableList(proj, "ds", []catalog.TableSummary{
			{Ref: catalog.TableRef{Project: proj, Dataset: "ds", Table: "daily_metric"}, Type: catalog.TableTypeTable},
		})
	}
	cs.PutTableList("zzz-pinned", "starred_ds", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "zzz-pinned", Dataset: "starred_ds", Table: "daily_metric"}, Type: catalog.TableTypeTable},
	})
	cs.PutTableList("zzz-pinned", "other_ds", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "zzz-pinned", Dataset: "other_ds", Table: "daily_metric"}, Type: catalog.TableTypeTable},
	})

	updates := make(chan Update, 64)
	s := New(Options{
		Catalog: cs,
		Explorer: app.ExplorerSnapshot{
			PriorityProjects: []string{"zzz-pinned"},
			PriorityDatasets: []catalog.DatasetRef{{Project: "zzz-pinned", Dataset: "starred_ds"}},
		},
	}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	u := runSessionSearch(t, s, updates, Request{Prompt: "metric", Mode: Names, Sources: Catalog})
	if len(u.Hits) < 2 {
		t.Fatalf("expected prioritized hits, got %+v", u.Hits)
	}
	if u.Hits[0].Object.Project != "zzz-pinned" || u.Hits[0].Object.Dataset != "starred_ds" {
		t.Fatalf("first hit = %s.%s.%s, want zzz-pinned.starred_ds.daily_metric",
			u.Hits[0].Object.Project, u.Hits[0].Object.Dataset, u.Hits[0].Object.Name)
	}
	if u.Hits[1].Object.Project != "zzz-pinned" || u.Hits[1].Object.Dataset != "other_ds" {
		t.Fatalf("second hit = %s.%s.%s, want zzz-pinned.other_ds.daily_metric",
			u.Hits[1].Object.Project, u.Hits[1].Object.Dataset, u.Hits[1].Object.Name)
	}
}

func TestTelescopeCatalogGrammarOverIndexAndTableObjectsOnly(t *testing.T) {
	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	cs.PutProjects([]catalog.ProjectSummary{{ID: "prod-proj"}, {ID: "dev-proj"}})
	cs.PutDatasetList("prod-proj", []catalog.DatasetSummary{
		{Ref: catalog.DatasetRef{Project: "prod-proj", Dataset: "sales_us"}, Location: "US"},
		{Ref: catalog.DatasetRef{Project: "prod-proj", Dataset: "finance"}, Location: "EU"},
	})
	cs.PutTableList("prod-proj", "sales_us", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "prod-proj", Dataset: "sales_us", Table: "daily_orders"}, Type: catalog.TableTypeTable},
		{Ref: catalog.TableRef{Project: "prod-proj", Dataset: "sales_us", Table: "staging_orders"}, Type: catalog.TableTypeView},
	})
	cs.PutTableList("prod-proj", "finance", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "prod-proj", Dataset: "finance", Table: "daily_orders"}, Type: catalog.TableTypeTable},
	})
	cs.PutRoutineList("prod-proj", "sales_us", []catalog.ObjectSummary{{Name: "orders_fn", Type: "SCALAR_FUNCTION"}})
	cs.PutModelList("prod-proj", "sales_us", []catalog.ObjectSummary{{Name: "orders_model", Type: "LINEAR_REG"}})

	live := &fakeCatalogSearch{
		remote: map[string][]catalog.SearchHit{
			"orders": {
				{Kind: catalog.SearchKindProject, Project: "orders-proj", Name: "orders-proj"},
				{Kind: catalog.SearchKindRoutine, Project: "prod-proj", Dataset: "sales_us", Name: "remote_orders_fn"},
				{Kind: catalog.SearchKindTable, Project: "prod-proj", Dataset: "sales_us", Name: "remote_orders_tbl", TableType: catalog.TableTypeTable},
			},
		},
	}

	updates := make(chan Update, 64)
	s := New(Options{
		Catalog: cs,
		Explorer: app.ExplorerSnapshot{
			CatalogSearch: live,
		},
	}, func(u Update) { updates <- u })
	s.liveDelay = 0
	t.Cleanup(func() { s.Close(); <-s.Done() })

	// Substring ds: qualifier + tb: qualifier works over the catalog index.
	u := runSessionSearch(t, s, updates, Request{Prompt: "ds:sales tb:orders -staging", Mode: Names, Sources: Catalog})
	got := hitFullIDs(u.Hits)
	if !got["prod-proj.sales_us.daily_orders"] || got["prod-proj.sales_us.staging_orders"] || got["prod-proj.finance.daily_orders"] {
		t.Fatalf("ds:sales tb:orders -staging = %v", got)
	}

	// TableObjectsOnly enforces kind restrictions even on live CatalogSearch hits.
	restricted := runSessionSearch(t, s, updates, Request{Prompt: "orders", Mode: Names, Sources: Catalog, TableObjectsOnly: true})
	for _, h := range restricted.Hits {
		if h.Key.Kind == catalog.SearchKindProject || h.Key.Kind == catalog.SearchKindRoutine {
			t.Fatalf("TableObjectsOnly leaked %v: %+v", h.Key.Kind, h)
		}
	}
	rgot := hitFullIDs(restricted.Hits)
	if !rgot["prod-proj.sales_us.remote_orders_tbl"] || !rgot["prod-proj.sales_us.orders_model"] {
		t.Fatalf("TableObjectsOnly missed allowed objects: %v", rgot)
	}
}

func TestTelescopeCatalogNotEvictedByOtherSources(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib, err := store.OpenLibrary(dir, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	wbDir := filepath.Join(dir, "synthetic")
	for i := range resultLimit + 15 {
		p := filepath.Join(wbDir, fmt.Sprintf("orders_report_%03d.sql", i))
		if werr := os.WriteFile(p, []byte("SELECT 1\n"), 0o600); werr != nil {
			t.Fatal(werr)
		}
	}
	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Flush() })

	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	cs.PutTableList("proj", "sales", []catalog.TableSummary{
		{Ref: catalog.TableRef{Project: "proj", Dataset: "sales", Table: "daily_orders"}, Type: catalog.TableTypeTable},
	})

	updates := make(chan Update, 64)
	s := New(Options{Workspace: w, Catalog: cs}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	u := runSessionSearch(t, s, updates, Request{Prompt: "orders", Mode: All, Sources: AllSources})
	got := hitFullIDs(u.Hits)
	if !got["proj.sales.daily_orders"] {
		t.Fatalf("catalog substring hit was evicted by %d query hits (catalog hits: %v)", len(u.Hits), got)
	}
	// Queries are still present as well (Telescope is a superset).
	var queryHits int
	for _, h := range u.Hits {
		if h.Key.Source == Queries {
			queryHits++
		}
	}
	if queryHits != resultLimit {
		t.Fatalf("expected %d query hits alongside catalog hits, got %d", resultLimit, queryHits)
	}
}

func TestTelescopeLiveSearchDebounceCancelsSupersededRequests(t *testing.T) {
	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	live := &fakeCatalogSearch{
		remote: map[string][]catalog.SearchHit{
			"orders": {
				{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "orders", TableType: catalog.TableTypeTable},
			},
		},
	}

	updates := make(chan Update, 64)
	s := New(Options{
		Catalog: cs,
		Explorer: app.ExplorerSnapshot{
			PriorityProjects: []string{"p"},
			PriorityDatasets: []catalog.DatasetRef{{Project: "p", Dataset: "d"}},
			CatalogSearch:    live,
		},
	}, func(u Update) { updates <- u })
	s.liveDelay = 40 * time.Millisecond
	t.Cleanup(func() { s.Close(); <-s.Done() })

	// Typing rapidly supersedes earlier prompts before the debounce expires.
	s.Search(Request{Prompt: "or", Mode: Names, Sources: Catalog})
	s.Search(Request{Prompt: "ord", Mode: Names, Sources: Catalog})
	u := runSessionSearch(t, s, updates, Request{Prompt: "orders", Mode: Names, Sources: Catalog})

	if !hitFullIDs(u.Hits)["p.d.orders"] {
		t.Fatalf("missing live hit p.d.orders: %+v", u.Hits)
	}

	live.mu.Lock()
	defer live.mu.Unlock()
	if len(live.reqs) != 1 || live.reqs[0].Query != "orders" || live.reqs[0].LocalOnly {
		t.Fatalf("live requests = %+v, want single non-local request for orders", live.reqs)
	}
	if !slices.Equal(live.reqs[0].PriorityProjects, []string{"p"}) || len(live.reqs[0].PriorityDatasets) != 1 {
		t.Fatalf("live request lost priorities: %+v", live.reqs[0])
	}
	if strings.Contains(u.Note, "error") {
		t.Fatalf("unexpected note: %q", u.Note)
	}
}

// TestTelescopeLiveSearchOfShortQualifiers checks that qualifiers too short
// alone to search BigQuery for, but long enough together, still reach the
// live search, with the predicate.
func TestTelescopeLiveSearchOfShortQualifiers(t *testing.T) {
	live := &fakeCatalogSearch{}
	updates := make(chan Update, 64)
	s := New(Options{Explorer: app.ExplorerSnapshot{CatalogSearch: live}}, func(u Update) { updates <- u })
	s.liveDelay = 0
	t.Cleanup(func() { s.Close(); <-s.Done() })

	runSessionSearch(t, s, updates, Request{Prompt: "p:a ds:b", Mode: Names, Sources: Catalog})

	live.mu.Lock()
	defer live.mu.Unlock()
	if len(live.reqs) != 1 {
		t.Fatalf("live requests = %+v, want one", live.reqs)
	}
	p := live.reqs[0].Predicate
	if !slices.Equal(p.Project.Must, []string{"a"}) || !slices.Equal(p.Dataset.Must, []string{"b"}) || live.reqs[0].Query != "" {
		t.Errorf("live request = %+v, want p:a ds:b as its predicate", live.reqs[0])
	}
}

// TestTelescopeCatalogGrammarFiltersBeforeLimit checks that negated and
// subtree terms reach the catalog with the request, so they narrow the
// candidates before its limit instead of after: 250 names that the negated
// term drops must not hide the one name it keeps.
func TestTelescopeCatalogGrammarFiltersBeforeLimit(t *testing.T) {
	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	const dropped = 250 // above catalogGrammarLimit
	cs.PutProjects([]catalog.ProjectSummary{{ID: "prod-proj"}})
	cs.PutDatasetList("prod-proj", []catalog.DatasetSummary{
		{Ref: catalog.DatasetRef{Project: "prod-proj", Dataset: "sales"}, Location: "US"},
	})
	tables := make([]catalog.TableSummary, 0, dropped+1)
	for i := range dropped {
		name := fmt.Sprintf("a_daily_orders_%03d", i)
		tables = append(tables, catalog.TableSummary{Ref: catalog.TableRef{Project: "prod-proj", Dataset: "sales", Table: name}, Type: catalog.TableTypeTable})
	}
	tables = append(tables,
		catalog.TableSummary{Ref: catalog.TableRef{Project: "prod-proj", Dataset: "sales", Table: "z_weekly_orders"}, Type: catalog.TableTypeTable},
		catalog.TableSummary{Ref: catalog.TableRef{Project: "prod-proj", Dataset: "sales", Table: "m_orders"}, Type: catalog.TableTypeView},
	)
	cs.PutTableList("prod-proj", "sales", tables)

	updates := make(chan Update, 64)
	s := New(Options{Catalog: cs}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	// A bare term matches the hit's detail text (its type), which the
	// catalog does not hold. A negated bare term drops the names it holds
	// before the limit, and drops a hit whose project or dataset holds it,
	// as in the Explorer.
	for prompt, want := range map[string]string{
		"m_orders view":  "prod-proj.sales.m_orders",
		"orders -daily":  "prod-proj.sales.z_weekly_orders",
		"weekly -sales":  "",
		"weekly -prod":   "",
		"weekly -strawb": "prod-proj.sales.z_weekly_orders",
	} {
		u := runSessionSearch(t, s, updates, Request{Prompt: prompt, Mode: Names, Sources: Catalog})
		ids := hitFullIDs(u.Hits)
		if want == "" {
			if ids["prod-proj.sales.z_weekly_orders"] {
				t.Errorf("%q kept prod-proj.sales.z_weekly_orders", prompt)
			}
			continue
		}
		if !ids[want] {
			t.Errorf("%q missed %s: %d hits, note %q", prompt, want, len(u.Hits), u.Note)
		}
	}

	// An accented term also finds the name spelled without the accent.
	u := runSessionSearch(t, s, updates, Request{Prompt: "ds:sales tb:wéekly", Mode: Names, Sources: Catalog})
	if !hitFullIDs(u.Hits)["prod-proj.sales.z_weekly_orders"] {
		t.Errorf("ds:sales tb:wéekly missed prod-proj.sales.z_weekly_orders: %d hits, note %q", len(u.Hits), u.Note)
	}

	for _, prompt := range []string{"orders -daily", "tb:orders -tb:daily", "ds:sales orders -daily"} {
		u := runSessionSearch(t, s, updates, Request{Prompt: prompt, Mode: Names, Sources: Catalog})
		got := hitFullIDs(u.Hits)
		if !got["prod-proj.sales.z_weekly_orders"] {
			t.Errorf("%q missed prod-proj.sales.z_weekly_orders: %d hits, note %q", prompt, len(u.Hits), u.Note)
		}
		for id := range got {
			if strings.Contains(id, "daily") {
				t.Errorf("%q kept %s", prompt, id)
			}
		}
	}
}
