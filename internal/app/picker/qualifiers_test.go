package picker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
