package picker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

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

func TestRepro_TBOmitsModelsAndRoutinesInCatalogSearch(t *testing.T) {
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

func TestRepro_BareNegationFailsToExcludeDatasetAndProject(t *testing.T) {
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

func TestRepro_GrepSQLAndRegexMangledByGrammarAndHighlighter(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	libDir := filepath.Join(dir, "queries")
	if err = os.MkdirAll(libDir, 0o700); err != nil {
		t.Fatal(err)
	}
	qPath := filepath.Join(libDir, "audit.sql")
	sqlBody := "-- u:alice@example.com\nSELECT -1 AS sentinel FROM t\n"
	if err = os.WriteFile(qPath, []byte(sqlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	lib, err := store.OpenFolder(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Flush() }()

	// 1. User chooses Grep SQL + Regex and searches for `u:[a-z]+@example\.com`
	u := runSyncSessionSearch(t, Options{Workspace: ws}, Request{
		Prompt:  `u:[a-z]+@example\.com`,
		Mode:    SQL,
		Sources: Queries,
		Regex:   true,
	})
	if len(u.Hits) == 0 {
		t.Errorf("Grep SQL + Regex for %q returned 0 hits on %q because parseGrammar stripped u: and disabled Queries source!",
			`u:[a-z]+@example\.com`, sqlBody)
	}

	// 2. User chooses literal Grep SQL for `SELECT -1` and checks highlighted spans.
	req := Request{Prompt: "SELECT -1", Mode: SQL, Sources: Queries, Regex: false}
	uLit := runSyncSessionSearch(t, Options{Workspace: ws}, req)
	if len(uLit.Hits) != 1 {
		t.Fatalf("expected 1 literal SQL hit, got %d", len(uLit.Hits))
	}
	hl := NewHighlighter(req)
	cell := uLit.Hits[0].Cells().Match
	spans := hl.Spans(cell)
	var bolded []string
	for _, s := range spans {
		bolded = append(bolded, cell[s.Start:s.End])
	}
	t.Logf("cell=%q bolded=%q", cell, bolded)
	if !slices.Contains(bolded, "SELECT -1") {
		t.Errorf("Grep SQL highlighter failed to highlight literal %q in %q; bolded=%q (treated -1 as negated grammar term)",
			"SELECT -1", cell, bolded)
	}
}

func TestRepro_InvalidUTF8ContinuationBlowsPastExcerptBound(t *testing.T) {
	// 2 MiB of invalid UTF-8 continuation bytes (0x80) on a single SQL line.
	hugeInvalid := "SELECT " + strings.Repeat("\x80", 2<<20)
	m, err := compile(Request{Prompt: "SELECT", Mode: SQL})
	if err != nil {
		t.Fatal(err)
	}
	h, ok := m.contentMatch(context.Background(), hugeInvalid, Hit{Key: Key{Source: Queries}})
	if !ok {
		t.Fatal("expected contentMatch to match SELECT")
	}
	t.Logf("len(Hit.Excerpt) = %d bytes (expected <= ~387 bytes)", len(h.Excerpt))
	if len(h.Excerpt) > 1024 {
		t.Errorf("Hit.Excerpt grew to %d bytes (%.1f MiB), violating 384-byte excerpt bound!",
			len(h.Excerpt), float64(len(h.Excerpt))/(1<<20))
	}

	// Also verify previewMemory bounds its start/end UTF-8 backoff on huge invalid UTF-8.
	hugePreview := strings.Repeat("\x80", 2<<20)
	prev, err := previewMemory(context.Background(), hugePreview, Hit{Line: 1, previewOffset: 0, previewLine: 1})
	if err != nil {
		t.Fatalf("previewMemory: %v", err)
	}
	if len(prev) > 4*previewBytes {
		t.Errorf("previewMemory grew to %d bytes on invalid UTF-8", len(prev))
	}
}
