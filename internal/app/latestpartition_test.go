package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
)

func deniedErr() error {
	return &bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied: Table bqui-demo:raw.events"}
}

// fakeFinder plays the catalog's search through a view.
type fakeFinder struct {
	filter PartitionFilter
	err    error
	block  bool // waits for ctx

	mu    sync.Mutex
	bases []bq.QueryRequest
}

func (f *fakeFinder) LatestPartition(ctx context.Context, _ bq.TableRef, base bq.QueryRequest) (PartitionFilter, error) {
	f.mu.Lock()
	f.bases = append(f.bases, base)
	f.mu.Unlock()

	if f.block {
		<-ctx.Done()

		return PartitionFilter{}, ctx.Err()
	}

	return f.filter, f.err
}

func (f *fakeFinder) Prefetch(bq.TableRef) {}

func (f *fakeFinder) ViewLayout(context.Context, bq.TableRef) (*catalog.TableMeta, bool) {
	return nil, false
}

func (f *fakeFinder) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.bases)
}

func finderRunner(t *testing.T, be *partitionedBackend, f PartitionFinder) *Runner {
	t.Helper()

	return NewRunner(RunnerOptions{
		Backend: be, Metadata: be, Partitions: f, SpillDir: t.TempDir(), Post: func(fn func()) { fn() },
	})
}

func partitionsLookups(reqs []bq.QueryRequest) int {
	n := 0

	for _, r := range reqs {
		if strings.Contains(r.SQL, "INFORMATION_SCHEMA.PARTITIONS") {
			n++
		}
	}

	return n
}

// An authorized view (its tables out of reach) previews through the
// finder: the filter it found, under the preview's billing and limits,
// with the "finding" hint first. Control: without a finder the same view
// fails on the table's access.
func TestPreviewAuthorizedViewUsesFinder(t *testing.T) {
	be := newPartitionedBackend("events")
	be.denied = true
	finder := &fakeFinder{filter: PartitionFilter{Column: "DT_EVENTS", Since: "'2026-11-20'"}}
	rn := finderRunner(t, be, finder)

	var heard []string

	plan, err := rn.EstimatePreview(context.Background(), viewRef(1),
		bq.QueryRequest{Project: "bill", MaxBytesBilled: 1 << 30}, func(s string) { heard = append(heard, s) })
	if err != nil {
		t.Fatal(err)
	}

	if len(heard) != 1 || heard[0] != FindingPartitionText {
		t.Errorf("progress heard %q", heard)
	}

	if b := finder.bases[0]; b.Project != "bill" || b.MaxBytesBilled != 1<<30 {
		t.Errorf("finder base %+v", b)
	}

	text := EstimateText(plan, 0, nil)
	if !strings.HasPrefix(text, "Shows the most recent data of bqui-demo.raw.events (DT_EVENTS >= '2026-11-20')") {
		t.Errorf("text %q", text)
	}

	s := wait(t, rn.PreviewQuery(viewRef(1), bq.QueryRequest{Project: "bill"}, time.Minute))
	if s.State != RunDone || s.Err != nil {
		t.Fatalf("state %v, err %v", s.State, s.Err)
	}

	reqs := be.sent()
	//nolint:unqueryvet // the SQL a preview runs
	want := "SELECT * FROM `bqui-demo.analytics.v_1` WHERE `DT_EVENTS` >= '2026-11-20' LIMIT 128"

	if last := reqs[len(reqs)-1]; last.SQL != want {
		t.Errorf("last query %q, want %q", last.SQL, want)
	}

	if n := partitionsLookups(reqs); n != 0 || finder.calls() != 1 {
		t.Errorf("%d partitions lookups, %d searches; want 0 and 1", n, finder.calls())
	}

	// Control: no finder, so only the denied lookup.
	ctl := newPartitionedBackend("events")
	ctl.denied = true

	s = wait(t, partitionedRunner(t, ctl).PreviewQuery(viewRef(1), bq.QueryRequest{Project: "bill"}, time.Minute))
	if s.State != RunFailed || !strings.Contains(s.Err.Error(), "Access Denied") {
		t.Errorf("without a finder: state %v, err %v; want the access error", s.State, s.Err)
	}
}

// When the search fails, a readable table's partitions decide; when
// they fail too, the search's error stands, unless there was no catalog
// to search.
func TestPreviewFinderFallsBackToLookup(t *testing.T) {
	searchErr := errors.New("search failed")

	cases := []struct {
		name    string
		err     error
		denied  bool
		wantErr string // "" for success with the lookup's filter
	}{
		{"readable", searchErr, false, ""},
		{"denied", searchErr, true, "search failed"},
		{"no catalog", errNoCatalog, true, "Access Denied"},
		{"no catalog, readable", errNoCatalog, false, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			be := newPartitionedBackend("events")
			be.denied = tc.denied

			plan, err := finderRunner(t, be, &fakeFinder{err: tc.err}).
				EstimatePreview(context.Background(), viewRef(1), bq.QueryRequest{Project: "p"}, nil)

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err %v, want %q", err, tc.wantErr)
				}

				return
			}

			if err != nil || len(plan.Filters) != 1 || plan.Filters[0].Since != "'2026-12-01'" {
				t.Fatalf("plan %+v, %v; want the lookup's filter", plan, err)
			}
		})
	}
}

// A view over two such tables: the first filter from the search, the
// second from the other table's partitions; one search.
func TestPreviewFinderThenLookup(t *testing.T) {
	be := newPartitionedBackend("events", "clicks")
	finder := &fakeFinder{filter: PartitionFilter{Column: "DT_EVENTS", Since: "'2026-11-20'"}}

	plan, err := finderRunner(t, be, finder).EstimatePreview(context.Background(), viewRef(1), bq.QueryRequest{Project: "p"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(plan.Filters) != 2 || plan.Filters[0].Table != tableOf("events") || plan.Filters[0].Since != "'2026-11-20'" ||
		plan.Filters[1].Table != tableOf("clicks") || plan.Filters[1].Since != "'2026-12-01'" {
		t.Errorf("filters %+v", plan.Filters)
	}

	if finder.calls() != 1 || partitionsLookups(be.sent()) != 1 {
		t.Errorf("%d searches, %d lookups; want 1 and 1", finder.calls(), partitionsLookups(be.sent()))
	}
}

// A search past its bound fails naming it, and the estimate line says
// the search was slow, not the dry run.
func TestPreviewSearchTimeout(t *testing.T) {
	be := newPartitionedBackend("events")
	be.denied = true

	e := NewPreviewEstimates(be, be, nil)
	e.finder = &fakeFinder{block: true}
	e.searchTimeout = 50 * time.Millisecond

	start := time.Now()

	_, err := e.Estimate(context.Background(), viewRef(1), bq.QueryRequest{Project: "p"}, 128, nil)
	if !errors.Is(err, errPartitionSearchSlow) || !errors.Is(err, context.DeadlineExceeded) ||
		!strings.Contains(err.Error(), "50ms") || time.Since(start) > 5*time.Second {
		t.Fatalf("err %v after %s", err, time.Since(start))
	}

	want := "Could not estimate the scan: finding the most recent partition took more than 15 seconds."
	if got := EstimateText(PreviewPlan{}, 0, err); got != want {
		t.Errorf("text %q, want %q", got, want)
	}
}

// The last resort (no recent window had data) filters before today.
func TestPreviewBeforeTodayFilter(t *testing.T) {
	be := newPartitionedBackend("events")
	be.denied = true
	finder := &fakeFinder{filter: PartitionFilter{Column: "DT_EVENTS", Op: "<", Since: "CURRENT_DATE()"}}
	rn := finderRunner(t, be, finder)

	s := wait(t, rn.PreviewQuery(viewRef(1), bq.QueryRequest{Project: "p"}, time.Minute))
	if s.State != RunDone || s.Err != nil {
		t.Fatalf("state %v, err %v", s.State, s.Err)
	}

	reqs := be.sent()
	if last := reqs[len(reqs)-1].SQL; !strings.Contains(last, "WHERE `DT_EVENTS` < CURRENT_DATE() LIMIT") {
		t.Errorf("last query %q", last)
	}

	if !strings.HasSuffix(s.Title, "where DT_EVENTS < CURRENT_DATE()") {
		t.Errorf("title %q", s.Title)
	}
}

// searchFilter maps each kind of catalog answer.
func TestSearchFilter(t *testing.T) {
	view := viewRef(1)
	cases := []struct {
		name string
		res  *catalog.LatestPartitionResult
		want PartitionFilter
		err  string
	}{
		{"exact", &catalog.LatestPartitionResult{
			HasPartition: true, HasData: true, Column: "dt", Since: "'2026-12-01'", FilterSQL: "`dt` >= '2026-12-01'",
		}, PartitionFilter{Column: "dt", Since: "'2026-12-01'"}, ""},
		{"range", &catalog.LatestPartitionResult{
			HasPartition: true, HasData: true, IsRange: true, Column: "k", Since: "1000",
		}, PartitionFilter{Column: "k", Since: "1000"}, ""},
		{"before today", &catalog.LatestPartitionResult{
			HasPartition: true, Column: "ts", FilterSQL: "`ts` < CURRENT_TIMESTAMP()", Source: catalog.LatestPartitionSourceFallback,
		}, PartitionFilter{Column: "ts", Op: "<", Since: "CURRENT_TIMESTAMP()"}, ""},
		{"empty table", &catalog.LatestPartitionResult{HasPartition: true, Column: "dt"}, PartitionFilter{}, "no partition with rows"},
		{"no partition", &catalog.LatestPartitionResult{Source: catalog.LatestPartitionSourceNone}, PartitionFilter{}, "no partition column"},
		{"nil", nil, PartitionFilter{}, "no partition column"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := searchFilter(view, tc.res)
			if tc.err != "" {
				if !errors.Is(err, ErrPreviewFilter) || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err %v, want %q", err, tc.err)
				}

				return
			}

			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// A catalog finder without a store reports errNoCatalog (the planning
// then uses the partitions lookup) and its prefetch is a no-op.
func TestCatalogPartitionsWithoutStore(t *testing.T) {
	c := CatalogPartitions(func() *catalog.Store { return nil })
	c.Prefetch(viewRef(1))

	if _, err := c.LatestPartition(context.Background(), viewRef(1), bq.QueryRequest{Project: "p"}); !errors.Is(err, errNoCatalog) {
		t.Errorf("err %v, want errNoCatalog", err)
	}
}
