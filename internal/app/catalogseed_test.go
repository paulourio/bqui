package app

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// recordSeed is a CatalogSeed that keeps what it is given.
type recordSeed struct {
	mu       sync.Mutex
	datasets map[string][]catalog.DatasetSummary
	tables   map[string][]catalog.TableSummary
	routines map[string][]catalog.ObjectSummary
	models   map[string][]catalog.ObjectSummary
	hits     []string
}

func newRecordSeed() *recordSeed {
	return &recordSeed{
		datasets: map[string][]catalog.DatasetSummary{},
		tables:   map[string][]catalog.TableSummary{},
		routines: map[string][]catalog.ObjectSummary{},
		models:   map[string][]catalog.ObjectSummary{},
	}
}

func (r *recordSeed) PutDatasetList(project string, ds []catalog.DatasetSummary) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.datasets[project] = ds
}

func (r *recordSeed) PutTableList(project, dataset string, ts []catalog.TableSummary) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tables[project+"."+dataset] = ts
}

func (r *recordSeed) PutRoutineList(project, dataset string, rs []catalog.ObjectSummary) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routines[project+"."+dataset] = rs
}

func (r *recordSeed) PutModelList(project, dataset string, ms []catalog.ObjectSummary) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.models[project+"."+dataset] = ms
}

func (r *recordSeed) RecordDatasetHit(project, dataset string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hits = append(r.hits, project+"."+dataset)
}

func seedBackend() *truncBackend {
	return &truncBackend{
		datasets: []bq.Dataset{
			{Ref: bq.DatasetRef{Project: "p1", Dataset: "d1"}, Location: "US", FriendlyName: "Sales"},
			{Ref: bq.DatasetRef{Project: "p1", Dataset: "d2"}, Location: "EU"},
		},
		tables: []bq.TableEntry{
			{Ref: bq.TableRef{Project: "p1", Dataset: "d1", Table: "t1"}, Type: "TABLE", CreationTime: 1_700_000_000_000},
			{Ref: bq.TableRef{Project: "p1", Dataset: "d1", Table: "v1"}, Type: "VIEW"},
		},
		routines: []*bigquery.Routine{
			{RoutineReference: &bigquery.RoutineReference{RoutineId: "r1"}, RoutineType: "SCALAR_FUNCTION"},
		},
		models: []*bigquery.Model{
			{ModelReference: &bigquery.ModelReference{ModelId: "m1"}, ModelType: "LINEAR_REG"},
		},
	}
}

// Expanding a project and a dataset gives the seed both listings, with
// their locations, names and types, and records the dataset as used.
func TestExplorerSeedsCatalog(t *testing.T) {
	e, l := newTestExplorer(t, seedBackend())
	seed := newRecordSeed()

	l.do(func() {
		e.SetCatalogSeed(seed)
		e.SetProjects([]string{"p1"})
	})

	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))
	expandAndWait(t, e, l, find(t, e, l, "p1", "d1", ""))

	seed.mu.Lock()
	defer seed.mu.Unlock()

	ds := seed.datasets["p1"]
	if len(ds) != 2 || ds[0].Ref != (catalog.DatasetRef{Project: "p1", Dataset: "d1"}) || ds[0].Location != "US" || ds[0].FriendlyName != "Sales" {
		t.Fatalf("datasets seeded: %+v", ds)
	}

	ts := seed.tables["p1.d1"]
	if len(ts) != 2 || ts[0].Type != catalog.TableTypeTable || ts[1].Type != catalog.TableTypeView || ts[0].CreationTime.UnixMilli() != 1_700_000_000_000 {
		t.Fatalf("tables seeded: %+v", ts)
	}

	rs := seed.routines["p1.d1"]
	if len(rs) != 1 || rs[0].Name != "r1" || rs[0].Type != "SCALAR_FUNCTION" {
		t.Fatalf("routines seeded: %+v", rs)
	}

	ms := seed.models["p1.d1"]
	if len(ms) != 1 || ms[0].Name != "m1" || ms[0].Type != "LINEAR_REG" {
		t.Fatalf("models seeded: %+v", ms)
	}

	if len(seed.hits) != 1 || seed.hits[0] != "p1.d1" {
		t.Fatalf("hits: %v, want [p1.d1]", seed.hits)
	}
}

// A listing cut at maxListedObjects is not seeded (the index pages it
// itself); the opened dataset still counts as used. Control: one under
// the cap is seeded.
func TestExplorerSeedSkipsCutListings(t *testing.T) {
	prev := maxListedObjects
	t.Cleanup(func() { maxListedObjects = prev })

	for _, tc := range []struct {
		limit int
		want  bool
	}{{limit: 2, want: false}, {limit: 3, want: true}} {
		maxListedObjects = tc.limit

		e, l := newTestExplorer(t, seedBackend())
		seed := newRecordSeed()

		l.do(func() {
			e.SetCatalogSeed(seed)
			e.SetProjects([]string{"p1"})
		})

		expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))
		expandAndWait(t, e, l, find(t, e, l, "p1", "d1", ""))

		seed.mu.Lock()
		_, gotDS := seed.datasets["p1"]
		_, gotT := seed.tables["p1.d1"]
		hits := len(seed.hits)
		seed.mu.Unlock()

		if gotDS != tc.want || gotT != tc.want || hits != 1 {
			t.Errorf("limit %d: datasets seeded %v, tables seeded %v, hits %d; want %v, %v, 1", tc.limit, gotDS, gotT, hits, tc.want, tc.want)
		}
	}
}

// Routines and models reach the seed with their list times; one without
// times passes zero.
func TestSeedRoutineAndModelTimes(t *testing.T) {
	created, modified := time.UnixMilli(1_700_000_000_000), time.UnixMilli(1_700_000_500_000)
	ds := bq.DatasetRef{Project: "p", Dataset: "d"}
	seed := newRecordSeed()

	seedRoutines(seed, ds, []*bigquery.Routine{
		{RoutineReference: &bigquery.RoutineReference{RoutineId: "r"}, CreationTime: created.UnixMilli(), LastModifiedTime: modified.UnixMilli()},
		{RoutineReference: &bigquery.RoutineReference{RoutineId: "r0"}},
	})
	seedModels(seed, ds, []*bigquery.Model{
		{ModelReference: &bigquery.ModelReference{ModelId: "m"}, CreationTime: created.UnixMilli(), LastModifiedTime: modified.UnixMilli()},
	})

	rs, ms := seed.routines["p.d"], seed.models["p.d"]
	if len(rs) != 2 || !rs[0].CreationTime.Equal(created) || !rs[0].ModifiedTime.Equal(modified) {
		t.Errorf("routines seeded %+v", rs)
	}

	if len(rs) == 2 && (!rs[1].CreationTime.IsZero() || !rs[1].ModifiedTime.IsZero()) {
		t.Errorf("a routine without times got %+v", rs[1])
	}

	if len(ms) != 1 || !ms[0].CreationTime.Equal(created) || !ms[0].ModifiedTime.Equal(modified) {
		t.Errorf("models seeded %+v", ms)
	}
}

// A seeded model's modification time is what a catalog window matches,
// end to end through a real store.
func TestSeededModelMatchesWindow(t *testing.T) {
	opts := bqconfig.DefaultLSPOptions()
	opts.BigQueryAPIEnabled = false
	opts.CacheDir = t.TempDir()

	st, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = st.Close() })

	now := time.Now()
	ds := bq.DatasetRef{Project: "p", Dataset: "d"}
	seedDatasets(st, "p", []bq.Dataset{{Ref: ds, Location: "US"}})
	seedModels(st, ds, []*bigquery.Model{{
		ModelReference:   &bigquery.ModelReference{ModelId: "churn"},
		CreationTime:     now.Add(-400 * 24 * time.Hour).UnixMilli(),
		LastModifiedTime: now.Add(-48 * time.Hour).UnixMilli(),
	}})

	found := func(since time.Time) bool {
		res := st.SearchCached(catalog.SearchRequest{
			Query:     "churn",
			Kinds:     []catalog.SearchObjectKind{catalog.SearchKindModel},
			Predicate: catalog.SearchPredicate{Window: catalog.TimeWindow{Since: since}},
			Limit:     10,
		})

		return slices.ContainsFunc(res.Hits, func(h catalog.SearchHit) bool { return h.Name == "churn" })
	}

	if !found(now.Add(-72 * time.Hour)) {
		t.Error("a model modified 2 days ago misses past:3d")
	}

	if found(now.Add(-24 * time.Hour)) {
		t.Error("a model modified 2 days ago matches past:1d")
	}
}

// Without a seed nothing is shared (and nothing breaks).
func TestExplorerWithoutSeed(t *testing.T) {
	e, l := newTestExplorer(t, seedBackend())
	l.do(func() { e.SetProjects([]string{"p1"}) })
	expandAndWait(t, e, l, find(t, e, l, "p1", "", ""))
}
