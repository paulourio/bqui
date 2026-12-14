package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// uiLoop runs posted functions on a single goroutine, like the AppKit main
// thread, and lets tests run code there synchronously.
type uiLoop struct {
	ch      chan func()
	mu      sync.Mutex
	changes []uint64
}

func newUILoop(t *testing.T) *uiLoop {
	t.Helper()

	l := &uiLoop{ch: make(chan func(), 256)}
	done := make(chan struct{})

	go func() {
		for {
			select {
			case fn := <-l.ch:
				fn()
			case <-done:
				return
			}
		}
	}()

	t.Cleanup(func() { close(done) })

	return l
}

func (l *uiLoop) post(fn func()) { l.ch <- fn }

func (l *uiLoop) do(fn func()) {
	done := make(chan struct{})
	l.ch <- func() { fn(); close(done) }
	<-done
}

func (l *uiLoop) changed(id uint64) {
	l.mu.Lock()
	l.changes = append(l.changes, id)
	l.mu.Unlock()
}

func newTestExplorer(t *testing.T, be Backend) (*Explorer, *uiLoop) {
	t.Helper()

	l := newUILoop(t)
	e := NewExplorer(be, l.post, l.changed)
	t.Cleanup(e.Close)

	return e, l
}

// expandAndWait expands a node and waits until it finished loading.
func expandAndWait(t *testing.T, e *Explorer, l *uiLoop, id uint64) {
	t.Helper()

	l.do(func() { e.Expand(id) })

	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		var done bool

		l.do(func() { done = e.Loaded(id) })

		if done {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatalf("node %d did not load", id)
}

func titles(e *Explorer, l *uiLoop, id uint64) []string {
	var out []string

	l.do(func() {
		for _, k := range e.Children(id) {
			n, _ := e.Tree().Node(k)
			out = append(out, n.Title)
		}
	})

	return out
}

func find(t *testing.T, e *Explorer, l *uiLoop, project, dataset, name string) uint64 {
	t.Helper()

	var (
		id uint64
		ok bool
	)

	l.do(func() { id, ok = e.Find(project, dataset, name) })

	if !ok {
		t.Fatalf("node %s.%s.%s not found", project, dataset, name)
	}

	return id
}

// TestExplorerCloseDoesNotWaitForPost closes the explorer while a finished
// load waits in post, as objc.MainQueued waits at its bound for the UI
// thread that is running Close. Close used to wait for that post.
func TestExplorerCloseDoesNotWaitForPost(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	post := func(func()) {
		entered <- struct{}{}
		<-release
	}

	e := NewExplorer(&FakeBackend{}, post, func(uint64) {})
	e.SetProjects([]string{FakeProject})
	e.Expand(e.Children(RootID)[0])

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("control: the load never posted its result")
	}

	closed := make(chan struct{})
	go func() { e.Close(); close(closed) }()

	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close waited for a load blocked in post")
	}
}

func TestExplorerLazyLoadsAndShowsPlaceholder(t *testing.T) {
	e, l := newTestExplorer(t, &FakeBackend{Latency: 50 * time.Millisecond})
	l.do(func() { e.SetProjects([]string{"bigquery-public-data", FakeProject}) })

	if got := titles(e, l, RootID); strings.Join(got, ",") != "bigquery-public-data,"+FakeProject {
		t.Fatalf("projects = %v", got)
	}

	pub := find(t, e, l, "bigquery-public-data", "", "")

	l.do(func() {
		if !e.Expandable(pub) {
			t.Error("unloaded project must be expandable")
		}

		e.Expand(pub)
	})

	if got := titles(e, l, pub); len(got) != 1 || got[0] != "Loading…" {
		t.Fatalf("while loading = %v", got)
	}

	expandAndWait(t, e, l, pub)

	got := titles(e, l, pub)
	if len(got) != 10 || got[0] != "austin_bikeshare" || got[len(got)-1] != "wikipedia" {
		t.Fatalf("datasets = %v", got)
	}
}

func TestExplorerDatasetKindsShardsRoutinesModels(t *testing.T) {
	e, l := newTestExplorer(t, &FakeBackend{})
	l.do(func() { e.SetProjects([]string{"bigquery-public-data"}) })

	pub := find(t, e, l, "bigquery-public-data", "", "")
	expandAndWait(t, e, l, pub)

	ga := find(t, e, l, "bigquery-public-data", "google_analytics_sample", "")
	expandAndWait(t, e, l, ga)

	if got := titles(e, l, ga); !slices.Contains(got, "ga_sessions_(366)") || len(got) > 10 {
		t.Fatalf("sharded tables not grouped: %v", got)
	}

	group := find(t, e, l, "bigquery-public-data", "google_analytics_sample", "ga_sessions_")

	var info ObjectInfo

	l.do(func() { info, _ = e.Info(group) })

	if info.Kind != KindShardGroup || len(info.Shards) != 366 || info.Shards[0] != "ga_sessions_20170801" {
		t.Fatalf("group = %+v (first %v)", info.Kind, info.Shards[:1])
	}

	if info.SQLName() != "`bigquery-public-data.google_analytics_sample.ga_sessions_*`" || info.ObjectRef().Table != "ga_sessions_20170801" {
		t.Errorf("group refs: %s %v", info.SQLName(), info.ObjectRef())
	}

	odd := ObjectInfo{Kind: KindTable, Project: "p", Dataset: "d", Name: "t`x"}
	if odd.SQLName() != "`p.d.t\\`x`" || odd.SQLPath() != "p.d.t`x" {
		t.Errorf("a name with a backtick: SQLName %s, SQLPath %s", odd.SQLName(), odd.SQLPath())
	}

	crypto := find(t, e, l, "bigquery-public-data", "crypto_bitcoin", "")
	expandAndWait(t, e, l, crypto)

	tx := find(t, e, l, "bigquery-public-data", "crypto_bitcoin", "transactions")
	l.do(func() { info, _ = e.Info(tx) })

	if info.Kind != KindView {
		t.Errorf("transactions kind = %v", info.Kind)
	}

	udfs := find(t, e, l, "bigquery-public-data", "persistent_udfs", "")
	expandAndWait(t, e, l, udfs)

	if n := len(titles(e, l, udfs)); n < 10 {
		t.Errorf("routines = %d", n)
	}

	ml := find(t, e, l, "bigquery-public-data", "ml_datasets", "")
	expandAndWait(t, e, l, ml)

	m := find(t, e, l, "bigquery-public-data", "ml_datasets", "bqml_kmeans_model")
	l.do(func() { info, _ = e.Info(m) })

	if info.Kind != KindModel {
		t.Errorf("model kind = %v", info.Kind)
	}

	ext := find(t, e, l, "bigquery-public-data", "ml_datasets", "holidays_and_events_for_forecasting")
	l.do(func() { info, _ = e.Info(ext) })

	if info.Kind != KindExternalTable {
		t.Errorf("external kind = %v", info.Kind)
	}
}

func TestExplorerScaleAndFilter(t *testing.T) {
	e, l := newTestExplorer(t, &FakeBackend{})
	l.do(func() { e.SetProjects([]string{FakeProject, "bigquery-public-data"}) })

	demo := find(t, e, l, FakeProject, "", "")
	expandAndWait(t, e, l, demo)

	scale := find(t, e, l, FakeProject, FakeScaleDataset, "")
	expandAndWait(t, e, l, scale)

	if n := len(titles(e, l, scale)); n != FakeScaleTables {
		t.Fatalf("scale tables = %d", n)
	}

	pub := find(t, e, l, "bigquery-public-data", "", "")
	expandAndWait(t, e, l, pub)

	samples := find(t, e, l, "bigquery-public-data", "samples", "")
	expandAndWait(t, e, l, samples)

	l.do(func() { e.SetFilter("SHAKES") })

	if got := titles(e, l, RootID); len(got) != 1 || got[0] != "bigquery-public-data" {
		t.Fatalf("filtered roots = %v", got)
	}

	if got := titles(e, l, samples); len(got) != 1 || got[0] != "shakespeare" {
		t.Fatalf("filtered samples = %v", got)
	}

	// A matching container keeps all its children visible.
	l.do(func() { e.SetFilter("samples") })

	if n := len(titles(e, l, samples)); n != 7 {
		t.Errorf("children of matching dataset = %d", n)
	}

	l.do(func() { e.SetFilter("") })

	if n := len(titles(e, l, scale)); n != FakeScaleTables {
		t.Errorf("filter not cleared: %d", n)
	}
}

type failingBackend struct {
	FakeBackend
	fail bool
	mu   sync.Mutex
}

func (f *failingBackend) ListDatasets(ctx context.Context, project string, all bool) ([]bq.Dataset, error) {
	f.mu.Lock()
	fail := f.fail
	f.mu.Unlock()

	if fail {
		return nil, errors.New("bq: list datasets p: googleapi: Error 403: Access Denied")
	}

	return f.FakeBackend.ListDatasets(ctx, project, all)
}

func TestExplorerErrorsAndRetry(t *testing.T) {
	be := &failingBackend{fail: true}
	e, l := newTestExplorer(t, be)
	l.do(func() { e.SetProjects([]string{FakeProject}) })

	demo := find(t, e, l, FakeProject, "", "")
	expandAndWait(t, e, l, demo)

	got := titles(e, l, demo)
	if len(got) != 1 || !strings.Contains(got[0], "Access Denied") {
		t.Fatalf("error placeholder = %v", got)
	}

	be.mu.Lock()
	be.fail = false
	be.mu.Unlock()

	l.do(func() { e.Refresh(demo) })
	expandAndWait(t, e, l, demo)

	if got := titles(e, l, demo); len(got) != 2 {
		t.Fatalf("after refresh = %v", got)
	}
}

func TestBuildDatasetEntriesSingleShardNotGrouped(t *testing.T) {
	o := ObjectInfo{Project: "p", Dataset: "d"}
	l := datasetListing{
		tables: []bq.TableEntry{
			{Ref: bq.TableRef{Table: "events_20240101"}, Type: "TABLE"},
			{Ref: bq.TableRef{Table: "logs_20240101"}, Type: "TABLE"},
			{Ref: bq.TableRef{Table: "logs_20240102"}, Type: "TABLE"},
			{Ref: bq.TableRef{Table: "v_20240101"}, Type: "VIEW"},
		},
		routines: []*bigquery.Routine{{RoutineReference: &bigquery.RoutineReference{RoutineId: "fn"}, RoutineType: "SCALAR_FUNCTION"}},
	}

	var got []string
	for _, en := range buildDatasetEntries(o, l) {
		got = append(got, en.title)
	}

	if strings.Join(got, ",") != "events_20240101,fn,logs_(2),v_20240101" {
		t.Fatalf("entries = %v", got)
	}
}

func TestExplorerStarredOnly(t *testing.T) {
	e, l := newTestExplorer(t, &FakeBackend{})
	l.do(func() {
		e.SetProjects([]string{FakeProject, "bigquery-public-data"})
		e.SetStarred([]string{"bigquery-public-data.samples"})
	})

	pub := find(t, e, l, "bigquery-public-data", "", "")

	// Before loading, the project with a star stays visible; the other hides.
	l.do(func() { e.SetStarredOnly(true) })

	if got := titles(e, l, RootID); len(got) != 1 || got[0] != "bigquery-public-data" {
		t.Fatalf("starred roots = %v", got)
	}

	var projects []uint64

	l.do(func() { projects = e.StarredProjects() })

	if len(projects) != 1 || projects[0] != pub {
		t.Fatalf("starred projects = %v", projects)
	}

	expandAndWait(t, e, l, pub)

	if got := titles(e, l, pub); len(got) != 1 || got[0] != "samples" {
		t.Fatalf("starred datasets = %v", got)
	}

	samples := find(t, e, l, "bigquery-public-data", "samples", "")
	expandAndWait(t, e, l, samples)

	var starred bool

	l.do(func() { starred = e.IsStarred(samples) })

	if n := len(titles(e, l, samples)); n != 7 || !starred {
		t.Fatalf("starred dataset children = %d, starred %v", n, starred)
	}

	// Text filter and star filter combine.
	l.do(func() { e.SetFilter("shakes") })

	if got := titles(e, l, samples); len(got) != 1 || got[0] != "shakespeare" {
		t.Errorf("combined = %v", got)
	}

	l.do(func() { e.SetFilter(""); e.SetStarredOnly(false) })

	if n := len(titles(e, l, RootID)); n != 2 {
		t.Errorf("cleared = %d roots", n)
	}
}

func TestExplorerRestoresExpansionAsParentsLoad(t *testing.T) {
	e, l := newTestExplorer(t, &FakeBackend{})
	l.do(func() {
		e.RestoreExpanded([]string{"bigquery-public-data", "bigquery-public-data.samples", "gone-project"})
		e.SetProjects([]string{"bigquery-public-data", FakeProject})
	})

	pub := find(t, e, l, "bigquery-public-data", "", "")

	var pending []uint64

	l.do(func() { pending = e.PendingExpansions(RootID) })

	if len(pending) != 1 || pending[0] != pub {
		t.Fatalf("root pending = %v, want the public project %d", pending, pub)
	}

	expandAndWait(t, e, l, pub)
	samples := find(t, e, l, "bigquery-public-data", "samples", "")

	l.do(func() {
		pending = e.PendingExpansions(pub)
		e.SetExpanded(pub, true)
		e.SetExpanded(samples, true)
	})

	if len(pending) != 1 || pending[0] != samples {
		t.Fatalf("project pending = %v, want samples %d", pending, samples)
	}

	l.do(func() { pending = e.PendingExpansions(pub) })

	if len(pending) != 0 {
		t.Fatalf("pending expansions are not consumed: %v", pending)
	}

	var keys []string

	l.do(func() { keys = e.ExpandedKeys() })

	if strings.Join(keys, ",") != "bigquery-public-data,bigquery-public-data.samples" {
		t.Fatalf("expanded keys = %v", keys)
	}

	// Re-listing projects (pin/unpin) builds new nodes and asks for the
	// recorded expansion again; unlisted projects are forgotten.
	l.do(func() {
		e.SetProjects([]string{FakeProject, "bigquery-public-data"})
		pending = e.PendingExpansions(RootID)
	})

	if pub = find(t, e, l, "bigquery-public-data", "", ""); len(pending) != 1 || pending[0] != pub {
		t.Fatalf("after re-listing pending = %v, want %d", pending, pub)
	}

	l.do(func() {
		e.SetProjects([]string{FakeProject})
		keys = e.ExpandedKeys()
	})

	if len(keys) != 0 {
		t.Fatalf("keys of an unpinned project kept: %v", keys)
	}

	// Collapsing forgets the key.
	l.do(func() { e.SetProjects([]string{"bigquery-public-data"}) })
	pub = find(t, e, l, "bigquery-public-data", "", "")
	l.do(func() {
		e.SetExpanded(pub, true)
		e.SetExpanded(pub, false)
		keys = e.ExpandedKeys()
	})

	if len(keys) != 0 {
		t.Fatalf("collapsed key kept: %v", keys)
	}
}

func TestObjectInfoCanInsertCopyText(t *testing.T) {
	base := ObjectInfo{Project: "p", Dataset: "d", Name: "t"}

	for kind, want := range map[NodeKind]struct {
		insert bool
		copy   string
	}{
		KindRoot:             {false, ""},
		KindSection:          {false, ""},
		KindProject:          {false, "p"},
		KindDataset:          {false, "`p.d`"},
		KindTable:            {true, "`p.d.t`"},
		KindView:             {true, "`p.d.t`"},
		KindMaterializedView: {true, "`p.d.t`"},
		KindExternalTable:    {true, "`p.d.t`"},
		KindSnapshot:         {true, "`p.d.t`"},
		KindShardGroup:       {true, "`p.d.t*`"},
		KindRoutine:          {true, "`p.d.t`"},
		KindModel:            {false, "`p.d.t`"},
		KindPlaceholder:      {false, ""},
	} {
		o := base
		o.Kind = kind

		if o.CanInsert() != want.insert || o.CopyText() != want.copy {
			t.Errorf("%v: CanInsert %v CopyText %q; want %v %q", kind, o.CanInsert(), o.CopyText(), want.insert, want.copy)
		}
	}
}

func TestObjectInfoHasTableSchema(t *testing.T) {
	want := map[NodeKind]bool{
		KindRoot:             false,
		KindSection:          false,
		KindProject:          false,
		KindDataset:          false,
		KindTable:            true,
		KindView:             true,
		KindMaterializedView: true,
		KindExternalTable:    true,
		KindSnapshot:         true,
		KindShardGroup:       true,
		KindRoutine:          false,
		KindModel:            false,
		KindPlaceholder:      false,
	}

	if len(want) != len(kindNames) {
		t.Fatalf("the test covers %d kinds of %d", len(want), len(kindNames))
	}

	for kind, w := range want {
		if got := (ObjectInfo{Kind: kind, Project: "p", Dataset: "d", Name: "t"}).HasTableSchema(); got != w {
			t.Errorf("%v: HasTableSchema %v, want %v", kind, got, w)
		}
	}
}

type truncBackend struct {
	FakeBackend
	datasets []bq.Dataset
	tables   []bq.TableEntry
	routines []*bigquery.Routine
	models   []*bigquery.Model
}

func (b *truncBackend) ListDatasets(_ context.Context, _ string, _ bool) ([]bq.Dataset, error) {
	return b.datasets, nil
}

func (b *truncBackend) ListTables(_ context.Context, _ bq.DatasetRef) ([]bq.TableEntry, error) {
	return b.tables, nil
}

func (b *truncBackend) ListRoutines(_ context.Context, _ bq.DatasetRef) ([]*bigquery.Routine, error) {
	return b.routines, nil
}

func (b *truncBackend) ListModels(_ context.Context, _ bq.DatasetRef) ([]*bigquery.Model, error) {
	return b.models, nil
}

// TestExplorerTruncationIndicators verifies P3-08: hitting maxListedObjects
// appends a KindPlaceholder note for projects, datasets, and dataset objects,
// and StarredProjects skips root placeholders cleanly.
func TestExplorerTruncationIndicators(t *testing.T) {
	prev := maxListedObjects
	maxListedObjects = 2
	t.Cleanup(func() { maxListedObjects = prev })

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
	e, l := newTestExplorer(t, be)

	hasPlaceholder := func(parent uint64, substr string) bool {
		var found bool

		l.do(func() {
			for _, k := range e.Children(parent) {
				n, ok := e.Tree().Node(k)
				if ok && n.Kind == KindPlaceholder && strings.Contains(n.Title, substr) && n.Detail != "" {
					found = true
				}
			}
		})

		return found
	}

	// Below limit: no placeholder.
	l.do(func() { e.SetProjects([]string{"p1"}) })
	if hasPlaceholder(RootID, "Showing first") {
		t.Fatal("unexpected truncation placeholder below maxListedObjects")
	}

	// At limit: projects placeholder + StarredProjects ignores placeholder cleanly.
	l.do(func() {
		e.SetProjects([]string{"p1", "p2"})
		e.SetStarred([]string{"p1.d1"})
	})
	if !hasPlaceholder(RootID, "2 projects") {
		t.Fatalf("missing projects truncation placeholder in %v", titles(e, l, RootID))
	}

	var starred []uint64
	l.do(func() { starred = e.StarredProjects() })
	if len(starred) != 1 {
		t.Fatalf("StarredProjects = %v, want 1 starred project", starred)
	}

	// Expand p1 -> datasets at limit -> placeholder.
	p1 := find(t, e, l, "p1", "", "")
	expandAndWait(t, e, l, p1)
	if !hasPlaceholder(p1, "2 datasets") {
		t.Fatalf("missing datasets truncation placeholder in %v", titles(e, l, p1))
	}

	// Expand p1.d1 -> tables at limit -> placeholder.
	d1 := find(t, e, l, "p1", "d1", "")
	expandAndWait(t, e, l, d1)
	if !hasPlaceholder(d1, "2 objects") {
		t.Fatalf("missing objects truncation placeholder in %v", titles(e, l, d1))
	}
}

type gatedExplorerBackend struct {
	Backend
	dsStarted  chan struct{}
	dsRelease  chan struct{}
	tblStarted chan struct{}
	tblRelease chan struct{}
}

func (g *gatedExplorerBackend) ListDatasets(ctx context.Context, project string, all bool) ([]bq.Dataset, error) {
	if g.dsStarted != nil {
		select {
		case g.dsStarted <- struct{}{}:
		default:
		}
	}
	if g.dsRelease != nil {
		<-g.dsRelease
	}
	return g.Backend.ListDatasets(ctx, project, all)
}

func (g *gatedExplorerBackend) ListTables(ctx context.Context, ds bq.DatasetRef) ([]bq.TableEntry, error) {
	if g.tblStarted != nil {
		select {
		case g.tblStarted <- struct{}{}:
		default:
		}
	}
	if g.tblRelease != nil {
		<-g.tblRelease
	}
	return g.Backend.ListTables(ctx, ds)
}

// TestExplorerStaleLoadLeavesRootAlone: a load that finishes after
// SetProjects or Refresh replaced its node is dropped: it neither
// changes the root's info or state nor adds shard tables beside the
// projects.
func TestExplorerStaleLoadLeavesRootAlone(t *testing.T) {
	gate := &gatedExplorerBackend{
		Backend:    &FakeBackend{},
		tblStarted: make(chan struct{}, 1),
		tblRelease: make(chan struct{}),
	}
	// applied signals each posted callback once it has run on the UI loop.
	// The send never blocks the loop: the test drains the channel before
	// the callback it waits for.
	l := newUILoop(t)
	applied := make(chan struct{}, 16)
	signal := func() {
		select {
		case applied <- struct{}{}:
		default:
		}
	}
	e := NewExplorer(gate, func(fn func()) { l.post(func() { fn(); signal() }) }, l.changed)
	t.Cleanup(e.Close)

	l.do(func() { e.SetProjects([]string{"bigquery-public-data", FakeProject}) })
	pub := find(t, e, l, "bigquery-public-data", "", "")
	expandAndWait(t, e, l, pub)

	ga := find(t, e, l, "bigquery-public-data", "google_analytics_sample", "")
	l.do(func() { e.Expand(ga) })
	<-gate.tblStarted

	// While loadDataset(ga) is in flight, SetProjects refreshes the project list
	// (as happens on every launch when ListProjects finishes, or on UnpinProject).
	l.do(func() { e.SetProjects([]string{FakeProject}) })

	// Forget the callbacks that ran so far; the next one is ga's apply.
	for len(applied) > 0 {
		<-applied
	}

	close(gate.tblRelease)

	select {
	case <-applied:
	case <-time.After(5 * time.Second):
		t.Fatal("the stale load never posted its apply")
	}

	var (
		rootChildren []string
		rootInfo     ObjectInfo
		hasRootInfo  bool
		rootLoaded   bool
		staleLoaded  bool
	)
	l.do(func() {
		for _, cid := range e.Children(RootID) {
			n, _ := e.Tree().Node(cid)
			rootChildren = append(rootChildren, n.Kind.String()+":"+n.Title)
		}
		rootInfo, hasRootInfo = e.info[RootID]
		rootLoaded = e.state[RootID] == loaded
		staleLoaded = e.state[ga] == loaded
	})

	if len(rootChildren) != 1 || rootChildren[0] != "project:"+FakeProject {
		sample := rootChildren
		if len(sample) > 5 {
			sample = sample[:5]
		}
		t.Errorf("RootID children corrupted by stale loadDataset: count=%d (first 5=%v), want [project:%s]",
			len(rootChildren), sample, FakeProject)
	}
	if hasRootInfo {
		t.Errorf("e.info[RootID (0)] polluted with %+v, want none", rootInfo)
	}
	if rootLoaded || staleLoaded {
		t.Errorf("leaked loadState: e.state[RootID]==loaded:%v, e.state[stale ga=%d]==loaded:%v", rootLoaded, ga, staleLoaded)
	}
}
