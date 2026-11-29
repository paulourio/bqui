package editor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
)

// tableServer answers BigQuery tables.get for any table with a one-column
// schema.
func tableServer(t *testing.T) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) != 6 || parts[4] != "tables" {
			w.WriteHeader(http.StatusNotFound)

			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"tableReference": map[string]string{"projectId": parts[1], "datasetId": parts[3], "tableId": parts[5]},
			"type":           "TABLE",
			"schema":         map[string]any{"fields": []map[string]string{{"name": "id", "type": "INT64"}}},
		})
	}))
	t.Cleanup(srv.Close)

	return srv
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// TestStorePrunerDropsExpiredTables fetches table schemas through stores
// and ages them past the cache TTL. A store hides an expired entry but
// keeps it in memory, so the check moves the clock back inside the TTL: an
// entry the prune deleted stays gone, while the store the pruner does not
// know (the control) shows it again.
func TestStorePrunerDropsExpiredTables(t *testing.T) {
	srv := tableServer(t)
	clock := &testClock{now: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}

	var loops int

	p := &storePruner{every: func(time.Duration, func()) { loops++ }}
	ref := catalog.TableRef{Project: "p", Dataset: "d", Table: "t"}

	newStore := func(opts ...catalog.StoreOption) *catalog.Store {
		lsp := bqconfig.DefaultLSPOptions() // 24 h TTL
		lsp.CacheDir = t.TempDir()
		lsp.BigQueryAPIEnabled = true

		rest := catalog.NewRestClient(catalog.WithBaseURL(srv.URL), catalog.WithHTTPClient(srv.Client()),
			catalog.WithTokenProvider(func(context.Context) (string, error) { return "", nil }))

		s, err := catalog.NewStore(lsp, append(opts, catalog.WithRestClient(rest), catalog.WithClock(clock.Now))...)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = s.Close() })

		if _, ok := s.WaitForTable(t.Context(), ref, 5*time.Second); !ok {
			t.Fatal("table was not fetched")
		}

		return s
	}

	pruned, control := newStore(p.option()), newStore()

	if loops != 1 || p.tracked() != 1 {
		t.Fatalf("loops started = %d, stores tracked = %d, want 1 and 1", loops, p.tracked())
	}

	clock.Add(23 * time.Hour)
	p.prune()

	if n := len(pruned.ListCachedTables()); n != 1 {
		t.Fatalf("%d cached tables before the TTL, want 1", n)
	}

	clock.Add(2 * time.Hour)
	p.prune()
	clock.Add(-2 * time.Hour)

	if n := len(pruned.ListCachedTables()); n != 0 {
		t.Errorf("pruned store: %d cached tables after the prune, want 0", n)
	}

	if n := len(control.ListCachedTables()); n != 1 {
		t.Errorf("control store: %d cached tables, want 1 (its expired entry is still in memory)", n)
	}
}

// TestStorePrunerForgetsCollectedStores checks that the pruner does not
// keep a store alive and stays within maxTrackedStores.
func TestStorePrunerForgetsCollectedStores(t *testing.T) {
	p := &storePruner{every: func(time.Duration, func()) {}}

	kept := make([]*catalog.Store, 0, maxTrackedStores)
	for range maxTrackedStores + 5 {
		s := &catalog.Store{}
		p.add(s)
		kept = append(kept, s)
	}

	if n := p.tracked(); n != maxTrackedStores {
		t.Fatalf("tracked %d stores, want the cap %d", n, maxTrackedStores)
	}

	runtime.KeepAlive(kept) // last use: the stores may be collected below
	runtime.GC()

	if n := len(p.live()); n != 0 {
		t.Errorf("%d stores still tracked after they were collected", n)
	}
}
