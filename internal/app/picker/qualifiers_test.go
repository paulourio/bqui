package picker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func runPickerSearch(t *testing.T, s *Session, updates <-chan Update, req Request) Update {
	t.Helper()

	gen := s.Search(req)
	deadline := time.After(5 * time.Second)

	for {
		select {
		case u := <-updates:
			if u.Generation == gen && u.Done {
				return u
			}
		case <-deadline:
			t.Fatal("timed out waiting for picker results")
		}
	}
}

// TestSnapshotOfHeaderlessFileReads: a snapshot of a .sql file without a
// header, whose ID lives in the database, previews and opens when the file
// is not the open tab.
func TestSnapshotOfHeaderlessFileReads(t *testing.T) {
	dir := t.TempDir()

	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	pathA := filepath.Join(dir, "alpha.sql")
	pathB := filepath.Join(dir, "beta.sql")

	for p, body := range map[string]string{pathA: "SELECT 'alpha current';\n", pathB: "SELECT 'beta active';\n"} {
		if werr := os.WriteFile(p, []byte(body), 0o600); werr != nil {
			t.Fatal(werr)
		}
	}

	lib.Invalidate()

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Flush() })

	if _, err := w.Open(pathA); err != nil {
		t.Fatal(err)
	}

	idA := w.FileID()
	if idA == "" {
		t.Fatal("alpha.sql has no file ID")
	}

	if _, err := db.AddSnapshot(t.Context(), idA, store.SnapshotSave, "SELECT 'archived_alpha_v1';", time.Now(), store.DefaultSnapshotLimits); err != nil {
		t.Fatal(err)
	}

	if _, err := w.Open(pathB); err != nil {
		t.Fatal(err)
	}

	updates := make(chan Update, 64)
	session := New(Options{Workspace: w}, func(u Update) { updates <- u })
	t.Cleanup(session.Close)

	got := runPickerSearch(t, session, updates, Request{Mode: SQL, Sources: Snapshots, Prompt: "archived_alpha_v1"})
	if len(got.Hits) != 1 {
		t.Fatalf("snapshot hits = %d, want 1: %+v", len(got.Hits), got.Hits)
	}

	hit := got.Hits[0]

	if text, err := session.Text(t.Context(), hit); err != nil || text != "SELECT 'archived_alpha_v1';" {
		t.Errorf("Text = %q, %v", text, err)
	}

	if _, err := session.ResolveOpen(t.Context(), hit); err != nil {
		t.Errorf("ResolveOpen: %v", err)
	}

	if _, err := session.Preview(t.Context(), hit); err != nil {
		t.Errorf("Preview: %v", err)
	}

	// Control: a hit naming another file's ID is gone.
	stale := hit
	stale.FileID = "00000000-0000-4000-8000-000000000000"

	if _, err := session.Text(t.Context(), stale); err == nil {
		t.Error("a snapshot of another file ID read as alpha.sql's")
	}
}

// TestLocalRunQualifiers: state:error, u: and -q: read local runs as the
// grammar says (docs/search-grammar.md 2.1).
func TestLocalRunQualifiers(t *testing.T) {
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

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Flush() })

	runs := []store.Run{
		{Project: "proj-a", Location: "US", JobID: "failed-local-job-1", SQL: "SELECT * FROM orders_fact", State: "failed", Error: "Not found", User: "analyst@example.com"},
		{Project: "proj-a", Location: "US", JobID: "cancelled-local-job-2", SQL: "SELECT 2", State: "cancelled", User: "other@example.com"},
		{Project: "proj-a", Location: "US", JobID: "done-local-job-3", SQL: "SELECT 3", State: "done", User: "other@example.com"},
	}

	for i, r := range runs {
		r.Started = time.Now().Add(time.Duration(i) * time.Second)
		if err := db.RecordRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}

	updates := make(chan Update, 64)
	session := New(Options{Workspace: w}, func(u Update) { updates <- u })
	t.Cleanup(session.Close)

	for _, c := range []struct {
		mode   Mode
		prompt string
		want   int
	}{
		{All, "state:error", 2},
		{All, "state:done", 1},
		{All, "u:analyst@example.com", 1},
		{All, "u:example.com", 3},
		{Names, "-q:orders_fact failed-local-job-1", 0},
		{Names, "-q:orders_fact local-job", 2},
		{Names, "failed-local-job-1", 1}, // control: no q: term
	} {
		got := runPickerSearch(t, session, updates, Request{Mode: c.mode, Sources: Jobs, Prompt: c.prompt})
		if n := len(hitNames(got, Jobs)); n != c.want {
			t.Errorf("%q: %d job hits, want %d (%v)", c.prompt, n, c.want, hitNames(got, Jobs))
		}
	}
}

// TestCatalogMetadataQualifiers: -tb: drops table hits from the metadata
// search, and p: narrows it instead of being searched as text.
func TestCatalogMetadataQualifiers(t *testing.T) {
	cs := windowStore(t)
	cs.PutTable(&catalog.TableMeta{
		Ref:    catalog.TableRef{Project: "p1", Dataset: "d1", Table: "users"},
		Type:   catalog.TableTypeTable,
		Schema: []catalog.ColumnMeta{{Name: "customer_email", Type: "STRING"}},
	})

	updates := make(chan Update, 64)
	session := New(Options{Catalog: cs}, func(u Update) { updates <- u })
	t.Cleanup(session.Close)

	for _, c := range []struct {
		prompt string
		want   int
	}{
		{"customer_email", 1}, // control
		{"-tb: customer_email", 0},
		{"p:p1 customer_email", 1},
		{"p:p2 customer_email", 0},
		{"ds:d1 customer_email", 1},
		{"-p:p1 customer_email", 0},
	} {
		got := runPickerSearch(t, session, updates, Request{Mode: All, Sources: Catalog, Prompt: c.prompt})

		n := 0
		for _, h := range got.Hits {
			if h.Field == MetadataField {
				n++
			}
		}

		if n != c.want {
			t.Errorf("%q: %d metadata hits, want %d", c.prompt, n, c.want)
		}
	}
}

// TestMinusWKeepsSnapshots: -w: drops workbooks and queries, not snapshots
// (docs/search-grammar.md 2.2).
func TestMinusWKeepsSnapshots(t *testing.T) {
	rest, g := parseGrammar("-w: revenue")
	r := g.apply(Request{Mode: All, Sources: AllSources, Prompt: "-w: revenue"}, rest)

	if r.Sources&Snapshots == 0 || r.Sources&Queries != 0 {
		t.Errorf("-w: sources = %b, want Snapshots kept (%b) and Queries dropped (%b)", r.Sources, Snapshots, Queries)
	}
}

type blockingJobsBackend struct {
	app.JobsBackend
	inFlight, maxInFlight atomic.Int32
	started               chan struct{}
}

func (b *blockingJobsBackend) ListJobs(ctx context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	if f.MinCreation.IsZero() && f.MaxCreation.IsZero() {
		return &bq.JobPage{}, nil // the zero window's page
	}

	cur := b.inFlight.Add(1)
	for {
		old := b.maxInFlight.Load()
		if cur <= old || b.maxInFlight.CompareAndSwap(old, cur) {
			break
		}
	}

	select {
	case b.started <- struct{}{}:
	default:
	}

	<-ctx.Done()
	b.inFlight.Add(-1)

	return nil, ctx.Err()
}

// TestWindowFetchesDoNotPileUp: alternating window and plain prompts keeps
// at most one window's jobs.list in flight.
func TestWindowFetchesDoNotPileUp(t *testing.T) {
	be := &blockingJobsBackend{started: make(chan struct{}, 64)}
	s := New(Options{Jobs: be, Filter: bq.JobFilter{Project: "synthetic-proj"}}, func(Update) {})

	defer func() {
		s.Close()
		<-s.Done()
	}()

	s.Search(Request{Mode: All, Sources: Jobs, Prompt: ""})

	waitStarted := func(what string) {
		t.Helper()
		select {
		case <-be.started:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not call jobs.list", what)
		}
	}

	for i := 1; i <= 8; i++ {
		s.Search(Request{Mode: All, Sources: Jobs, Prompt: fmt.Sprintf("past:%dd", i)})
		waitStarted(fmt.Sprintf("round %d", i))
		s.Search(Request{Mode: All, Sources: Jobs, Prompt: "orders"})
	}

	s.Search(Request{Mode: All, Sources: Jobs, Prompt: "past:99d"})
	waitStarted("the last window")

	if live, peak := be.inFlight.Load(), be.maxInFlight.Load(); live > 1 || peak > 1 {
		t.Errorf("window jobs.list calls in flight = %d (peak %d), want at most 1", live, peak)
	}
}

type captureCatalogSearch struct {
	mu   sync.Mutex
	reqs []catalog.SearchRequest
	hits []catalog.SearchHit
}

func (c *captureCatalogSearch) Search(_ context.Context, req catalog.SearchRequest, _ func(catalog.SearchUpdate)) catalog.SearchUpdate {
	c.mu.Lock()
	c.reqs = append(c.reqs, req)
	var matched []catalog.SearchHit
	for _, h := range c.hits {
		if len(req.Kinds) > 0 && !slices.Contains(req.Kinds, h.Kind) {
			continue
		}
		matched = append(matched, h)
	}
	c.mu.Unlock()
	return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone, Hits: matched}
}

func (c *captureCatalogSearch) Prefetch(catalog.IndexScope) {}

func runSyncSessionSearch(t *testing.T, opts Options, req Request) Update {
	t.Helper()
	updates := make(chan Update, 64)
	sess := New(opts, func(u Update) { updates <- u })
	defer func() {
		sess.Close()
		<-sess.Done()
	}()
	sess.liveDelay = 0
	gen := sess.Search(req)
	for u := range updates {
		if u.Generation == gen && u.Done {
			return u
		}
	}
	t.Fatal("updates closed before Done")
	return Update{}
}

// TestTBQualifierSearchesModelsAndRoutines: tb: asks the catalog for
// models and routines as well as tables.
func TestTBQualifierSearchesModelsAndRoutines(t *testing.T) {
	cs := &captureCatalogSearch{
		hits: []catalog.SearchHit{
			{Kind: catalog.SearchKindModel, Project: "analytics-prod", Dataset: "ml", Name: "churn_model"},
			{Kind: catalog.SearchKindRoutine, Project: "analytics-prod", Dataset: "udfs", Name: "parse_orders"},
		},
	}

	u := runSyncSessionSearch(t, Options{
		Explorer: app.ExplorerSnapshot{CatalogSearch: cs},
	}, Request{
		Prompt:  "tb:churn_model",
		Mode:    Names,
		Sources: Catalog,
	})

	cs.mu.Lock()
	reqs := slices.Clone(cs.reqs)
	cs.mu.Unlock()

	if len(reqs) == 0 {
		t.Fatalf("expected catalog search requests")
	}
	t.Logf("tb:churn_model sent Kinds=%v, returned %d hits", reqs[0].Kinds, len(u.Hits))
	if !slices.Contains(reqs[0].Kinds, catalog.SearchKindModel) || !slices.Contains(reqs[0].Kinds, catalog.SearchKindRoutine) {
		t.Errorf("tb: qualifier sent Kinds=%v, omitting SearchKindModel/SearchKindRoutine; got %d hits for model churn_model",
			reqs[0].Kinds, len(u.Hits))
	}
}

// TestBareNegationExcludesDatasetAndProject: a bare negated word drops
// hits whose dataset or project holds it.
func TestBareNegationExcludesDatasetAndProject(t *testing.T) {
	cs := &captureCatalogSearch{
		hits: []catalog.SearchHit{
			{Kind: catalog.SearchKindTable, Project: "corp-prod", Dataset: "staging_sales", Name: "orders", TableType: catalog.TableTypeTable},
			{Kind: catalog.SearchKindTable, Project: "corp-staging", Dataset: "core_sales", Name: "orders", TableType: catalog.TableTypeTable},
			{Kind: catalog.SearchKindTable, Project: "corp-prod", Dataset: "core_sales", Name: "orders", TableType: catalog.TableTypeTable},
		},
	}

	u := runSyncSessionSearch(t, Options{
		Explorer: app.ExplorerSnapshot{CatalogSearch: cs},
	}, Request{
		Prompt:  "orders -staging",
		Mode:    Names,
		Sources: Catalog,
	})

	for _, h := range u.Hits {
		if strings.Contains(h.Object.Dataset, "staging") || strings.Contains(h.Object.Project, "staging") {
			t.Errorf("query %q failed to exclude %s.%s.%s!", "orders -staging", h.Object.Project, h.Object.Dataset, h.Object.Name)
		}
	}
}
