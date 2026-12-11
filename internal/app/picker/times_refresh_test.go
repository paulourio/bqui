package picker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
)

// The tests here run Telescope's open-time refresh against a real catalog
// store whose BigQuery is a fake HTTP server, as bqlang's own object times
// tests do: the PARTITIONS copy query, tables.get and tables.list.

var refreshNow = time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

const copyID = "meta-proj.meta_ds.partitions"

// refreshClock is the store's and the sessions' clock.
type refreshClock struct{ ns atomic.Int64 }

func newRefreshClock() *refreshClock {
	c := &refreshClock{}
	c.ns.Store(refreshNow.UnixNano())

	return c
}

func (c *refreshClock) now() time.Time          { return time.Unix(0, c.ns.Load()).UTC() }
func (c *refreshClock) advance(d time.Duration) { c.ns.Add(int64(d)) }

// refreshFake answers tables.get from tables, the copy query from
// copyRows (project.dataset.table to its time), and counts the copy
// queries and any request it does not know.
type refreshFake struct {
	srv        *httptest.Server
	mu         sync.Mutex
	tables     map[string]string // "p/ds/t" to a tables.get body
	copyRows   map[string]time.Time
	copyQuery  int
	unexpected []string
}

func newRefreshFake(t *testing.T) *refreshFake {
	t.Helper()
	f := &refreshFake{tables: map[string]string{}, copyRows: map[string]time.Time{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)

	return f
}

func (f *refreshFake) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	path := strings.TrimPrefix(r.URL.Path, "/projects/")
	switch {
	case r.Method == http.MethodPost && path == "bill-proj/queries":
		f.serveQuery(w, r)

		return
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/jobs"):
		// The store dry-runs a fetched view to probe it; no times ride on
		// that.
		_, _ = w.Write([]byte(`{"status":{"state":"DONE"},"statistics":{"query":{}}}`))

		return
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/tables"):
		_, _ = w.Write([]byte(`{"tables":[]}`))

		return
	case r.Method == http.MethodGet && strings.Contains(path, "/tables/"):
		key := strings.Replace(strings.Replace(path, "/datasets/", "/", 1), "/tables/", "/", 1)
		f.mu.Lock()
		body, ok := f.tables[key]
		f.mu.Unlock()

		if ok {
			_, _ = w.Write([]byte(body))

			return
		}
	}

	f.mu.Lock()
	f.unexpected = append(f.unexpected, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	http.NotFound(w, r)
}

// serveQuery answers the copy query in jobs.query's shape: project,
// dataset, table and the time in microseconds, for rows newer than @w.
func (f *refreshFake) serveQuery(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var req struct {
		Query           string `json:"query"`
		QueryParameters []struct {
			Name           string `json:"name"`
			ParameterValue struct {
				Value string `json:"value"`
			} `json:"parameterValue"`
		} `json:"queryParameters"`
	}
	_ = json.Unmarshal(body, &req)

	if !strings.Contains(req.Query, "meta_ds") {
		f.mu.Lock()
		f.unexpected = append(f.unexpected, "query: "+req.Query)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"jobComplete":true,"rows":[]}`))

		return
	}

	var mark int64 = -1
	for _, p := range req.QueryParameters {
		if p.Name == "w" {
			mark, _ = strconv.ParseInt(p.ParameterValue.Value, 10, 64)
		}
	}

	f.mu.Lock()
	f.copyQuery++

	var rows []string
	for k, at := range f.copyRows {
		if at.UnixMicro() > mark {
			parts := strings.SplitN(k, ".", 3)
			rows = append(rows, fmt.Sprintf(`{"f":[{"v":%q},{"v":%q},{"v":%q},{"v":"%d"}]}`, parts[0], parts[1], parts[2], at.UnixMicro()))
		}
	}
	f.mu.Unlock()

	_, _ = w.Write([]byte(`{"jobComplete":true,"rows":[` + strings.Join(rows, ",") + `]}`))
}

func (f *refreshFake) copyQueries() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.copyQuery
}

func (f *refreshFake) check(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.unexpected) > 0 {
		t.Errorf("unexpected requests: %v", f.unexpected)
	}
}

// refreshStore is a store on f with BigQuery on, billing in bill-proj and
// INFORMATION_SCHEMA off, so only the copy runs.
func refreshStore(t *testing.T, f *refreshFake, clock *refreshClock) *catalog.Store {
	t.Helper()
	opts := bqconfig.DefaultLSPOptions()
	opts.BigQueryAPIEnabled = true
	opts.CacheDir = t.TempDir()
	opts.CacheTTLSeconds = 7 * 86400

	cs, err := catalog.NewStore(opts,
		catalog.WithClock(clock.now),
		catalog.WithIndexConfig(catalog.IndexConfig{
			BillingProject: "bill-proj", MaxConcurrency: 2, MaxRequestsPerSecond: 1000,
		}),
		catalog.WithRestClient(catalog.NewRestClient(
			catalog.WithBaseURL(f.srv.URL),
			catalog.WithHTTPClient(f.srv.Client()),
			catalog.WithTokenProvider(func(context.Context) (string, error) { return "", nil }),
		)),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	return cs
}

// copyGetter serves the copy's schema in the user's shape: no
// last_modified_time, partitioned by updated_at.
type copyGetter struct{}

func (copyGetter) GetTable(_ context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	if ref.String() != copyID {
		return nil, fmt.Errorf("no table %s", ref)
	}

	return &bigquery.Table{
		Location:         "US",
		TimePartitioning: &bigquery.TimePartitioning{Type: "DAY", Field: "updated_at"},
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "project_id", Type: "STRING"},
			{Name: "dataset_id", Type: "STRING"},
			{Name: "table_id", Type: "STRING"},
			{Name: "partition_id", Type: "STRING"},
			{Name: "updated_at", Type: "TIMESTAMP"},
		}},
	}, nil
}

// openTelescope opens a session that runs the refresh, waits for its
// outcome, and closes it.
func openTelescope(t *testing.T, cs *catalog.Store, ot *app.ObjectTimes, clock *refreshClock) {
	t.Helper()
	done := make(chan error, 1)
	in := app.TimesInput{CopyID: copyID, Billing: "bill-proj"}
	s := New(Options{
		Catalog: cs, Now: clock.now,
		RefreshTimes: ot.Telescope(cs, in, func(_ catalog.ObjectTimesRefresh, err error) { done <- err }),
	}, func(Update) {})

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("refresh: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh never finished")
	}

	s.Close()
	<-s.Done()
}

// windowSearch runs prompt on a Telescope session over the catalog.
func windowSearch(t *testing.T, cs *catalog.Store, clock *refreshClock, prompt string) []Hit {
	t.Helper()
	updates := make(chan Update, 64)
	s := New(Options{Catalog: cs, Now: clock.now}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	return runSessionSearch(t, s, updates, Request{Prompt: prompt, Mode: All, Sources: Catalog}).Hits
}

func hasHit(hits []Hit, name string) (Hit, bool) {
	for _, h := range hits {
		if h.Object.Name == name {
			return h, true
		}
	}

	return Hit{}, false
}

func listT1(cs *catalog.Store) {
	cs.PutDatasetList("p", []catalog.DatasetSummary{{Ref: catalog.DatasetRef{Project: "p", Dataset: "ds"}, Location: "US"}})
	cs.PutTableList("p", "ds", []catalog.TableSummary{{
		Ref: catalog.TableRef{Project: "p", Dataset: "ds", Table: "t1"}, Type: catalog.TableTypeTable,
		CreationTime: refreshNow.Add(-400 * 24 * time.Hour),
	}})
}

func TestTelescopeRefreshOnceWithinTTL(t *testing.T) {
	f := newRefreshFake(t)
	clock := newRefreshClock()
	cs := refreshStore(t, f, clock)
	listT1(cs)
	ot := &app.ObjectTimes{Tables: copyGetter{}}

	// Negative control: searching with a window, in the catalog and in the
	// Explorer, reads no times.
	cs.Search(t.Context(), catalog.SearchRequest{
		Predicate: catalog.SearchPredicate{Window: catalog.TimeWindow{Since: clock.now().Add(-48 * time.Hour)}},
		LocalOnly: true, Limit: 10,
	}, nil)

	e, do := loadTestExplorer(t, &explorerTestBackend{}, nil, nil, cs)
	do(func() { e.SetFilter("past:1d") })
	time.Sleep(600 * time.Millisecond)

	if n := f.copyQueries(); n != 0 {
		t.Fatalf("searching sent %d copy queries", n)
	}

	for range 3 {
		openTelescope(t, cs, ot, clock)
	}

	if n := f.copyQueries(); n != 1 {
		t.Errorf("three opens within a day sent %d copy queries, want 1", n)
	}

	clock.advance(25 * time.Hour)
	openTelescope(t, cs, ot, clock)

	if n := f.copyQueries(); n != 2 {
		t.Errorf("an open a day later: %d copy queries, want 2", n)
	}

	f.check(t)
}

func TestTelescopeCopyTimeFindsTable(t *testing.T) {
	f := newRefreshFake(t)
	f.copyRows["p.ds.t1"] = refreshNow.Add(-2 * time.Hour)
	clock := newRefreshClock()

	// Control: without an open, t1's creation time alone is out of the
	// window.
	fresh := refreshStore(t, f, clock)
	listT1(fresh)

	if _, ok := hasHit(windowSearch(t, fresh, clock, "past:1d"), "t1"); ok {
		t.Fatal("t1 matched past:1d before any refresh")
	}

	cs := refreshStore(t, f, clock)
	listT1(cs)
	openTelescope(t, cs, &app.ObjectTimes{Tables: copyGetter{}}, clock)

	if _, ok := hasHit(windowSearch(t, cs, clock, "past:1d"), "t1"); !ok {
		t.Error("t1 misses past:1d after the copy read its time")
	}

	f.check(t)
}

func tableJSON(table, typ string, created, modified time.Time, query string) string {
	view := ""
	if query != "" {
		view = fmt.Sprintf(`,"view":{"query":%q,"useLegacySql":false}`, query)
	}

	return fmt.Sprintf(`{"tableReference":{"projectId":"p","datasetId":"ds","tableId":%q},"type":%q,`+
		`"creationTime":"%d","lastModifiedTime":"%d","location":"US",`+
		`"schema":{"fields":[{"name":"id","type":"INT64"}]}%s}`,
		table, typ, created.UnixMilli(), modified.UnixMilli(), view)
}

func TestTelescopeViewTakesBaseTime(t *testing.T) {
	for _, tc := range []struct {
		name    string
		baseMod time.Time
		found   bool
	}{
		{"a recent base table", refreshNow.Add(-2 * time.Hour), true},
		{"control: an old base table", refreshNow.Add(-300 * 24 * time.Hour), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefreshFake(t)
			old := refreshNow.Add(-400 * 24 * time.Hour)
			f.tables["p/ds/b"] = tableJSON("b", "TABLE", old, tc.baseMod, "")
			f.tables["p/ds/v"] = tableJSON("v", "VIEW", old, refreshNow.Add(-300*24*time.Hour), "SELECT id FROM `p.ds.b`")
			clock := newRefreshClock()
			cs := refreshStore(t, f, clock)
			cs.PutDatasetList("p", []catalog.DatasetSummary{{Ref: catalog.DatasetRef{Project: "p", Dataset: "ds"}, Location: "US"}})
			cs.PutTableList("p", "ds", []catalog.TableSummary{
				{Ref: catalog.TableRef{Project: "p", Dataset: "ds", Table: "b"}, Type: catalog.TableTypeTable, CreationTime: old},
				{Ref: catalog.TableRef{Project: "p", Dataset: "ds", Table: "v"}, Type: catalog.TableTypeView, CreationTime: old},
			})

			for _, name := range []string{"b", "v"} {
				if _, ok := cs.WaitForTable(t.Context(), catalog.TableRef{Project: "p", Dataset: "ds", Table: name}, 5*time.Second); !ok {
					t.Fatalf("tables.get of %s did not land", name)
				}
			}

			// Lineage is written on the disk path: poll for it.
			var (
				h  Hit
				ok bool
			)
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if h, ok = hasHit(windowSearch(t, cs, clock, "past:1d"), "v"); ok || !tc.found {
					break
				}
			}

			if ok != tc.found {
				t.Fatalf("v found = %v, want %v", ok, tc.found)
			}

			if ok && h.Object.ModifiedTime.UnixMilli() != tc.baseMod.UnixMilli() {
				t.Errorf("v modified %v, want its base table's %v", h.Object.ModifiedTime, tc.baseMod)
			}

			f.check(t)
		})
	}
}
