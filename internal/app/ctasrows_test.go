package app

import (
	"context"
	"strconv"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// Which statements show the rows of a table they created: CTAS in its
// forms; not a plain CREATE TABLE, other DDL, DML or a query.
func TestShowsCreatedRowsDecision(t *testing.T) {
	cases := []struct {
		sql  string
		rows bool
	}{
		{"CREATE TABLE `bqui-demo.analytics.c1` AS SELECT 1 AS x", true},
		{"CREATE TEMP TABLE c2 AS SELECT 1 AS x", true},
		{"CREATE TEMPORARY TABLE c3 AS WITH w AS (SELECT 1 AS x) SELECT x FROM w", true},
		{"CREATE OR REPLACE TEMP TABLE c4 AS SELECT 1 AS x", true},
		{"CREATE TABLE c5 (x INT64)", false},
		{"INSERT INTO c5 SELECT 1", false},
		{"DROP TABLE c5", false},
		{"SELECT 1 AS x", false},
	}

	for _, c := range cases {
		f := &FakeBackend{}

		res, err := f.Query(context.Background(), bq.QueryRequest{SQL: c.sql})
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}

		sum := statementSummary(res, res.JobDetails)
		got := CreatedTable(sum, res.JobDetails) != nil

		if got != c.rows || (sum != nil && ShowsCreatedRows(sum.Statement) != c.rows) {
			t.Errorf("%s: statement %q, shows created rows %v, want %v", c.sql, res.Statement, got, c.rows)
		}
	}
}

// A CTAS run shows its summary alone, and so does reopening its job,
// until Load Rows (LoadCreatedRows) reads the created table: narrow
// tables read free tabledata.list without opening a Storage session,
// while wide tables read through PreviewStorage (single stream). After
// Load Rows, reopening the job reads them too; a Runner that never
// loaded them does not. A created table that is gone leaves the summary
// with the reason.
func TestRunnerCTASLoadsRowsOnDemand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		storage bool
		wide    bool
		want    int64
		source  string
	}{
		{"rest only", false, false, fakeCTASRows, "rest"},
		{"narrow with storage prefers tabledata.list", true, false, fakeCTASRows, "rest"},
		{"wide with storage uses PreviewStorage", true, true, 10, "storage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rn, be := newCTASRunner(t, tc.storage)
			be.wide = tc.wide
			be.noteCTAS(ctasTable, ctasSQL)

			started := rn.Start(bq.QueryRequest{SQL: ctasSQL})
			run := wait(t, started)
			before := wait(t, rn.OpenJob(*run.Job))

			for name, s := range map[string]RunSnapshot{"run": run, "reopened": before} {
				if s.State != RunDone || s.Grid != nil || s.ResultTable != nil || !CanLoadRows(s) ||
					s.Summary.Rows == nil || *s.Summary.Rows != ctasTable {
					t.Fatalf("%s before Load Rows: state %v, grid %v, result table %v, summary %+v (%v)",
						name, s.State, s.Grid != nil, s.ResultTable, s.Summary, s.Err)
				}
			}

			loaded := wait(t, rn.LoadCreatedRows(started))
			after := wait(t, rn.OpenJob(*run.Job))

			for name, s := range map[string]RunSnapshot{"loaded": loaded, "reopened after": after} {
				if s.State != RunDone || s.Grid == nil || s.ResultTable == nil || *s.ResultTable != ctasTable || CanLoadRows(s) {
					t.Fatalf("%s: state %v, grid %v, result table %v (%v)", name, s.State, s.Grid != nil, s.ResultTable, s.Err)
				}

				if rows, _, _ := s.Grid.Size(); rows != tc.want || s.Source != tc.source ||
					s.Summary == nil || s.Summary.Line != "Created table" || s.Summary.RowsNote != "" {
					t.Errorf("%s: %d rows (want %d), source %q (want %q), summary %+v",
						name, rows, tc.want, s.Source, tc.source, s.Summary)
				}
			}

			if loaded.Job == nil || *loaded.Job != *run.Job || loaded.SQL != run.SQL || loaded.Kind != run.Kind {
				t.Errorf("the loaded run is not a copy of the run: job %v, kind %q", loaded.Job, loaded.Kind)
			}

			// Control: another Runner (another window) never asked for them.
			other, _ := newCTASRunner(t, tc.storage)
			other.opts.Backend, other.opts.Metadata, other.opts.Jobs = be, be, be

			if s := wait(t, other.OpenJob(*run.Job)); s.Grid != nil || !CanLoadRows(s) {
				t.Errorf("a Runner that never loaded the rows read them (grid %v)", s.Grid != nil)
			}

			// The created table dropped since: Load Rows says why.
			be.dropCTAS(ctasTable)

			gone := wait(t, rn.LoadCreatedRows(started))
			if gone.Grid != nil || gone.ResultTable != nil || gone.Summary == nil || gone.Summary.RowsNote == "" {
				t.Errorf("dropped table: grid %v, result table %v, summary %+v", gone.Grid != nil, gone.ResultTable, gone.Summary)
			}
		})
	}
}

// TestCTASLoadRowsSmallWindowAndScroll checks that Load Rows on a large
// created table fetches a small initial window (DefaultPreviewRows) in one
// free tabledata.list request without touching Storage Read, and still pages
// further rows on scroll. For wide tables it uses PreviewStorage (1 stream),
// not the multi-stream query Storage opener.
func TestCTASLoadRowsSmallWindowAndScroll(t *testing.T) {
	t.Run("narrow table reads one small REST page and scrolls", func(t *testing.T) {
		meta := &previewMeta{rows: 5000, rowBytes: 200}
		storage := &countingOpener{rows: 5000, perBlob: 50}
		preview := &countingOpener{rows: 5000, perBlob: 50}

		be := &ctasBackend{}
		rn := NewRunner(RunnerOptions{
			Backend: be, Metadata: meta, Jobs: be,
			Storage: storage.open, PreviewStorage: preview.open,
			Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		started := rn.Start(bq.QueryRequest{SQL: ctasSQL})
		wait(t, started)

		r := rn.LoadCreatedRows(started)
		t.Cleanup(r.Close)

		s := wait(t, r)
		if s.State != RunDone || s.Source != "rest" || s.FetchErr != nil {
			t.Fatalf("Load Rows: state %v, source %q, err %v, fetchErr %v", s.State, s.Source, s.Err, s.FetchErr)
		}

		rows, _, _ := s.Grid.Size()
		if rows != results.DefaultPreviewRows || !s.More || s.TotalRows != 5000 {
			t.Fatalf("first load: rows %d (want %d), More %v, TotalRows %d", rows, results.DefaultPreviewRows, s.More, s.TotalRows)
		}

		if storage.opens.Load() != 0 || preview.opens.Load() != 0 {
			t.Errorf("narrow CTAS opened Storage sessions: query %d, preview %d", storage.opens.Load(), preview.opens.Load())
		}

		meta.mu.Lock()
		pages := append([]int64(nil), meta.pages...)
		meta.mu.Unlock()

		if len(pages) != 1 || pages[0] != results.DefaultPreviewRows {
			t.Errorf("initial tabledata.list pages = %v, want [%d]", pages, results.DefaultPreviewRows)
		}

		r.FetchMore(200)
		waitFor(t, func() bool {
			n, _, _ := s.Grid.Size()
			return n >= results.DefaultPreviewRows+200
		})
	})

	t.Run("wide table uses PreviewStorage and small window", func(t *testing.T) {
		meta := &previewMeta{rows: 5000, rowBytes: 64 << 10}
		storage := &countingOpener{rows: 5000, perBlob: 50}
		preview := &countingOpener{rows: 5000, perBlob: 50}

		be := &ctasBackend{}
		rn := NewRunner(RunnerOptions{
			Backend: be, Metadata: meta, Jobs: be,
			Storage: storage.open, PreviewStorage: preview.open,
			Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		started := rn.Start(bq.QueryRequest{SQL: ctasSQL})
		wait(t, started)

		r := rn.LoadCreatedRows(started)
		t.Cleanup(r.Close)

		s := wait(t, r)
		if s.State != RunDone || s.Source != "storage" || s.FetchErr != nil {
			t.Fatalf("Load Rows: state %v, source %q, err %v, fetchErr %v", s.State, s.Source, s.Err, s.FetchErr)
		}

		rows, _, _ := s.Grid.Size()
		if rows < results.DefaultPreviewRows || rows >= DefaultFetchWindow || !s.More {
			t.Fatalf("wide first load: rows %d (want ~%d, < %d), More %v", rows, results.DefaultPreviewRows, DefaultFetchWindow, s.More)
		}

		if preview.opens.Load() != 1 || storage.opens.Load() != 0 {
			t.Errorf("wide CTAS openers: preview %d (want 1), query %d (want 0)", preview.opens.Load(), storage.opens.Load())
		}
	})
}

// TestCTASLoadRowsFallsBackWhenStorageStallsOrFails checks that Load Rows on
// a wide created table does not hang indefinitely when Storage Read stalls
// (opening a session or waiting for its first batch) or fails with a
// fallback-eligible error, instead falling back to tabledata.list.
func TestCTASLoadRowsFallsBackWhenStorageStallsOrFails(t *testing.T) {
	cases := []struct {
		name         string
		opener       func(opens *int) StorageOpener
		wantCooldown bool
	}{
		{
			name: "open stalls",
			opener: func(opens *int) StorageOpener {
				return func(ctx context.Context, _ bq.TableRef) (StorageSession, error) {
					*opens++
					<-ctx.Done()

					return nil, ctx.Err()
				}
			},
			wantCooldown: true,
		},
		{
			name: "first batch stalls",
			opener: func(opens *int) StorageOpener {
				return func(context.Context, bq.TableRef) (StorageSession, error) {
					*opens++

					return stallingStorage{}, nil
				}
			},
			wantCooldown: true,
		},
		{
			name: "unavailable gRPC",
			opener: func(opens *int) StorageOpener {
				return func(context.Context, bq.TableRef) (StorageSession, error) {
					*opens++

					return nil, status.Error(codes.Unavailable, "proxy tunnel closed")
				}
			},
			wantCooldown: true,
		},
		{
			name: "required partition filter",
			opener: func(opens *int) StorageOpener {
				return func(context.Context, bq.TableRef) (StorageSession, error) {
					*opens++

					return nil, status.Error(codes.InvalidArgument,
						"Cannot query over table 'p.d.t' without a filter over column(s) 'dt' that can be used for partition elimination")
				}
			},
			wantCooldown: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta := &previewMeta{rows: 500, rowBytes: 64 << 10}
			be := &ctasBackend{}
			opens := 0

			rn := NewRunner(RunnerOptions{
				Backend: be, Metadata: meta, Jobs: be,
				PreviewStorage:      tc.opener(&opens),
				StorageStartTimeout: 40 * time.Millisecond,
				StorageCooldown:     time.Minute,
				Post:                func(fn func()) { fn() }, SpillDir: t.TempDir(),
			})

			started := rn.Start(bq.QueryRequest{SQL: ctasSQL})
			wait(t, started)

			s := wait(t, rn.LoadCreatedRows(started))
			if s.State != RunDone || s.Source != "rest" || s.Grid == nil || s.FetchErr != nil {
				t.Fatalf("first Load Rows: state %v, source %q, grid %v, err %v, fetchErr %v",
					s.State, s.Source, s.Grid != nil, s.Err, s.FetchErr)
			}

			if rows, _, _ := s.Grid.Size(); rows != results.DefaultPreviewRows || !s.More {
				t.Fatalf("first Load Rows: %d rows (more %v), want %d", rows, s.More, results.DefaultPreviewRows)
			}

			// A second Load Rows skips Storage during cool-down, or tries again when not cooled down.
			s2 := wait(t, rn.LoadCreatedRows(started))
			if s2.State != RunDone || s2.Source != "rest" || s2.Grid == nil {
				t.Fatalf("second Load Rows: state %v, source %q, err %v", s2.State, s2.Source, s2.Err)
			}

			wantOpens := 2
			if tc.wantCooldown {
				wantOpens = 1
			}

			if opens != wantOpens {
				t.Errorf("Storage opens = %d, want %d (cooldown %v)", opens, wantOpens, tc.wantCooldown)
			}
		})
	}

	t.Run("caller cancel does not fall back or cool down", func(t *testing.T) {
		meta := &previewMeta{rows: 500, rowBytes: 64 << 10}
		be := &ctasBackend{}
		entered := make(chan struct{}, 1)

		rn := NewRunner(RunnerOptions{
			Backend: be, Metadata: meta, Jobs: be,
			PreviewStorage: func(ctx context.Context, _ bq.TableRef) (StorageSession, error) {
				entered <- struct{}{}
				<-ctx.Done()

				return nil, ctx.Err()
			},
			StorageStartTimeout: 5 * time.Second,
			StorageCooldown:     time.Minute,
			Post:                func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		started := rn.Start(bq.QueryRequest{SQL: ctasSQL})
		wait(t, started)

		r := rn.LoadCreatedRows(started)
		<-entered
		r.Cancel()

		s := wait(t, r)
		if s.State != RunCancelled || s.Grid != nil {
			t.Fatalf("cancelled Load Rows: state %v, grid %v, err %v", s.State, s.Grid != nil, s.Err)
		}

		meta.mu.Lock()
		pages := len(meta.pages)
		meta.mu.Unlock()

		if pages != 0 || rn.storageCoolingDown() {
			t.Errorf("cancelled run fell back (%d pages) or cooled down (%v)", pages, rn.storageCoolingDown())
		}
	})
}

// CREATE TABLE IF NOT EXISTS on a table that exists did nothing: the
// summary says so and there are no rows to load (with AS SELECT or
// without).
func TestCTASSkippedHasNoRows(t *testing.T) {
	f := &FakeBackend{}

	for _, sql := range []string{
		"CREATE TABLE IF NOT EXISTS analytics.events AS SELECT 1 AS x",
		"CREATE TABLE IF NOT EXISTS analytics.events (x INT64)",
	} {
		res, err := f.Query(context.Background(), bq.QueryRequest{SQL: sql})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}

		sum := statementSummary(res, res.JobDetails)
		if sum == nil || sum.Rows != nil || sum.Line != "Table already exists: nothing was created" {
			t.Errorf("%s: summary %+v", sql, sum)
		}
	}

	// Control: the same CTAS on a new table has rows to load.
	res, err := f.Query(context.Background(), bq.QueryRequest{SQL: "CREATE TABLE IF NOT EXISTS analytics.events_new AS SELECT 1 AS x"})
	if err != nil {
		t.Fatal(err)
	}

	if sum := statementSummary(res, res.JobDetails); sum == nil || sum.Rows == nil || sum.Line != "Created table" {
		t.Errorf("a new table: summary %+v", sum)
	}
}

// The Runner remembers at most maxRowLoads loaded jobs, forgetting the
// oldest first.
func TestRowLoadsBound(t *testing.T) {
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	job := func(i int) bq.JobRef { return bq.JobRef{Project: "p", Location: "US", JobID: "j" + strconv.Itoa(i)} }

	for i := range maxRowLoads + 1 {
		rn.noteRowLoad(job(i))
	}

	rn.noteRowLoad(job(maxRowLoads)) // again: no second entry

	if rn.rowsLoaded(job(0)) || !rn.rowsLoaded(job(1)) || !rn.rowsLoaded(job(maxRowLoads)) || len(rn.loads.order) != maxRowLoads {
		t.Errorf("after %d loads: first %v, second %v, last %v, %d kept", maxRowLoads+1,
			rn.rowsLoaded(job(0)), rn.rowsLoaded(job(1)), rn.rowsLoaded(job(maxRowLoads)), len(rn.loads.order))
	}
}
