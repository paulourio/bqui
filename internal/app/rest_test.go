package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// TestRESTFirstPageNotRetained checks the published result drops the
// first page's raw JSON rows, for inline and paged results alike.
func TestRESTFirstPageNotRetained(t *testing.T) {
	rn, _ := newTestRunner(t)

	for _, sql := range []string{"SELECT * FROM orders LIMIT 25", "SELECT * FROM orders LIMIT 25000"} {
		r := rn.Start(bq.QueryRequest{SQL: sql})
		s := wait(t, r)

		if s.State != RunDone || s.Result == nil || s.Grid == nil {
			t.Fatalf("%s: snapshot = %+v", sql, s)
		}

		if s.Result.RawRows != nil {
			t.Errorf("%s: Result.RawRows keeps %d bytes of the first page", sql, len(s.Result.RawRows))
		}

		if s.Result.Schema == nil || s.Result.TotalRows == 0 {
			t.Errorf("%s: result lost its metadata: %+v", sql, s.Result)
		}

		r.Close()
	}
}

// rawFake serves FakeBackend pages through the optional rawPager method,
// as bq.Client does, counting the calls.
type rawFake struct {
	*FakeBackend

	raw atomic.Int32
}

func (f *rawFake) ResultPageRaw(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bq.RawPage, error) {
	f.raw.Add(1)

	page, err := f.ResultPage(ctx, job, token, maxRows)
	if err != nil {
		return nil, err
	}

	return bq.RawPageFrom(page)
}

// checkRESTRows compares grid rows with the old decode of the same rows.
func checkRESTRows(t *testing.T, s RunSnapshot, rows []int) {
	t.Helper()

	for _, i := range rows {
		got, err := s.Grid.Row(int64(i))
		if err != nil {
			t.Fatalf("row %d: %v", i, err)
		}

		want, err := bq.DecodeRows(FakeOrdersSchema().Fields, fakeOrderRows(i, 1))
		if err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(got, want[0]) {
			t.Errorf("row %d = %#v, want %#v", i, got, want[0])
		}
	}
}

func spillFiles(t *testing.T, dir string) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "bqui-result-*.spill"))
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// TestRESTResultsSpill checks REST pages are stored as raw JSON chunks in
// the run's spill file, read back through the grid's chunk cache with
// the same rows and line counts as the old in-memory decode.
func TestRESTResultsSpill(t *testing.T) {
	dir := t.TempDir()
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: dir})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25000"})
	if s := wait(t, r); s.State != RunDone || s.Source != "rest" {
		t.Fatalf("snapshot = %+v", s)
	}

	if files := spillFiles(t, dir); len(files) != 1 {
		t.Fatalf("spill files after the first window = %v", files)
	}

	if rows := fetchAll(t, r); rows != 25000 {
		t.Fatalf("rows = %d", rows)
	}

	s := r.Snapshot()
	checkRESTRows(t, s, []int{0, 999, 1000, 1023, 1024, 10999, 11000, 24999})

	want, err := bq.DecodeRows(FakeOrdersSchema().Fields, fakeOrderRows(0, 25000))
	if err != nil {
		t.Fatal(err)
	}

	lines := 0
	for _, n := range results.LineCounts(s.Grid.Fields(), want) {
		lines += n
	}

	if rows, got, complete := s.Grid.Size(); rows != 25000 || got != int64(lines) || !complete {
		t.Errorf("grid size = %d rows, %d lines (want %d), complete %v", rows, got, lines, complete)
	}

	if st := s.Grid.CacheStats(); st.ChunkEntries == 0 {
		t.Errorf("rows did not come through the chunk cache: %+v", st)
	}

	// Pages of 1000, 10k, 10k and 4k rows split into 1024-row chunks:
	// 1 + 10 + 10 + 4. They fit the cache's byte budget, so reading every
	// row leaves all of them cached.
	for i := range int64(25000) {
		if _, err := s.Grid.Row(i); err != nil {
			t.Fatal(err)
		}
	}

	if st := s.Grid.CacheStats(); st.ChunkEntries != 25 {
		t.Errorf("chunks after reading every row = %d, want 25 (pages in 1024-row chunks, all cached)", st.ChunkEntries)
	}

	r.Close()

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files after Close = %v", files)
	}
}

// TestRESTSpillFallback checks a run still pages REST results, in memory,
// when no spill file can be created.
func TestRESTSpillFallback(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: missing})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25000"})
	if s := wait(t, r); s.State != RunDone || s.Source != "rest" {
		t.Fatalf("snapshot = %+v", s)
	}

	if rows := fetchAll(t, r); rows != 25000 {
		t.Fatalf("rows = %d", rows)
	}

	checkRESTRows(t, r.Snapshot(), []int{0, 1024, 24999})
	r.Close()
}

// TestRESTSpillCap checks REST paging stops, truncated, once the spill
// file reaches the per-run cap.
func TestRESTSpillCap(t *testing.T) {
	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		FetchWindow: 1_000_000,
	})
	rn.SetMaxSpillBytes(1)

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25000"})
	s := wait(t, r)

	waitFor(t, func() bool { s = r.Snapshot(); return !s.More && !s.LoadingMore })

	if rows, _, _ := s.Grid.Size(); !s.Truncated || rows != 0 || !errors.Is(s.FetchErr, results.ErrSpillLimit) || r.spill.Bytes() != 0 {
		t.Errorf("truncated = %v at %d rows, want an empty spill with an explicit limit warning", s.Truncated, rows)
	}

	r.Close()
}

// TestRESTPagesUseRawPager checks REST paging and OpenJob take the raw
// JSON path when the backend offers it, with the same rows.
func TestRESTPagesUseRawPager(t *testing.T) {
	fake := &rawFake{FakeBackend: &FakeBackend{}}
	rn := NewRunner(RunnerOptions{
		Backend: fake, Metadata: fake.FakeBackend, Jobs: fake.FakeBackend,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25000"})
	if s := wait(t, r); s.State != RunDone || s.Source != "rest" {
		t.Fatalf("snapshot = %+v", s)
	}

	if rows := fetchAll(t, r); rows != 25000 {
		t.Fatalf("rows = %d", rows)
	}

	if fake.raw.Load() == 0 {
		t.Fatal("pages did not use ResultPageRaw")
	}

	checkRESTRows(t, r.Snapshot(), []int{0, 999, 1000, 1023, 1024, 10999, 11000, 24999})

	job := *r.Snapshot().Job
	r.Close()

	before := fake.raw.Load()

	o := rn.OpenJob(job)
	if s := wait(t, o); s.State != RunDone || s.Source != "rest" {
		t.Fatalf("open job snapshot = %+v", s)
	}

	if fake.raw.Load() == before {
		t.Error("OpenJob did not use ResultPageRaw")
	}

	checkRESTRows(t, o.Snapshot(), []int{0, 9999})
	o.Close()
}

func TestReopenedJobSpillCoverage(t *testing.T) {
	for _, storage := range []bool{false, true} {
		be := &FakeBackend{}
		ref := bq.JobRef{Project: "example", JobID: "source", Location: "US"}
		be.record(ref, bq.QueryRequest{}, time.Now(), &bq.QueryResult{Statement: "SELECT", Schema: FakeOrdersSchema(), TotalRows: 25_000}, nil, nil)
		opts := RunnerOptions{Backend: be, Jobs: be, Post: func(f func()) { f() }, SpillDir: t.TempDir(), MaxSpillBytes: 512 << 10}
		if storage {
			opts.Metadata = storageMeta{be}
			opts.Storage = func(context.Context, bq.TableRef) (StorageSession, error) {
				return fakeStorage{rows: 25000, perBlob: 1024}, nil
			}
		}
		r := NewRunner(opts).OpenJob(ref)
		s := wait(t, r)
		if s.State != RunDone || r.spill == nil {
			t.Fatal(s.State, s.Err)
		}
		_, _, cov := RunExportSource(r, false)
		if !s.Truncated || !cov.Sample || cov.Total != 25000 || cov.Loaded == 0 || r.spill.Bytes() > opts.MaxSpillBytes {
			t.Errorf("storage=%t coverage=%+v truncated=%t bytes=%d", storage, cov, s.Truncated, r.spill.Bytes())
		}
		r.Close()
	}
}

type reopenJobsBackend struct {
	FakeBackend
	dest bq.TableRef
}

func (b *reopenJobsBackend) GetJob(_ context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	return &bigquery.Job{
		JobReference: &bigquery.JobReference{ProjectId: ref.Project, JobId: ref.JobID},
		Status:       &bigquery.JobStatus{State: "DONE"},
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
			DestinationTable: &bigquery.TableReference{
				ProjectId: b.dest.Project, DatasetId: b.dest.Dataset, TableId: b.dest.Table,
			},
		}},
	}, nil
}

type estOverrideStorage struct {
	fakeStorage
	est int64
}

func (e estOverrideStorage) EstimatedRows() int64 { return e.est }

type ordersNumRowsMeta struct {
	FakeBackend
	numRows uint64
}

func (m *ordersNumRowsMeta) GetTable(context.Context, bq.TableRef) (*bigquery.Table, error) {
	return &bigquery.Table{Type: "TABLE", NumRows: m.numRows, Schema: FakeOrdersSchema()}, nil
}

func TestOpenJobStorageUsesExactTableNumRows(t *testing.T) {
	dest := bq.TableRef{Project: FakeProject, Dataset: "_anon", Table: "res1"}
	jb := &reopenJobsBackend{dest: dest}
	meta := &ordersNumRowsMeta{numRows: 100}
	rn := NewRunner(RunnerOptions{
		Backend:  jb,
		Jobs:     jb,
		Metadata: meta,
		Storage: func(context.Context, bq.TableRef) (StorageSession, error) {
			return estOverrideStorage{fakeStorage{rows: 100, perBlob: 100}, 105}, nil
		},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})

	r := rn.OpenJob(bq.JobRef{Project: FakeProject, JobID: "reopened-1"})
	defer r.Close()

	snap := wait(t, r)
	cov := SnapshotCoverage(snap)
	if cov.Total != 100 || cov.Sample {
		t.Errorf("complete 100-row reopened job over Storage has Coverage=%+v, want Total=100 Sample=false", cov)
	}
}

type skippedRowsFallbackBackend struct {
	FakeBackend
	warnings []*bigquery.ErrorProto
}

func (b *skippedRowsFallbackBackend) Query(context.Context, bq.QueryRequest) (*bq.QueryResult, error) {
	return &bq.QueryResult{
		Job:         &bq.JobRef{Project: FakeProject, JobID: "j-skip"},
		Destination: &bq.TableRef{Project: FakeProject, Dataset: "_anon", Table: "t-skip"},
		Schema:      &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "v", Type: "STRING"}}},
		RowsSkipped: true,
		TotalRows:   0,
		Warnings:    b.warnings,
	}, nil
}

func (b *skippedRowsFallbackBackend) ResultPageRaw(context.Context, bq.JobRef, string, int64) (*bq.RawPage, error) {
	return &bq.RawPage{
		Schema:      &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "v", Type: "STRING"}}},
		Rows:        []byte(`[{"f":[{"v":"row1"}]},{"f":[{"v":"row2"}]}]`),
		PageToken:   "more",
		TotalRows:   25_000,
		JobComplete: true,
	}, nil
}

func TestJobRestFallbackPreservesTotalRows(t *testing.T) {
	var logBuf bytes.Buffer
	be := &skippedRowsFallbackBackend{
		warnings: []*bigquery.ErrorProto{{Reason: "warning", Message: "deprecated udf"}},
	}
	rn := NewRunner(RunnerOptions{
		Backend: be,
		Storage: func(context.Context, bq.TableRef) (StorageSession, error) {
			return nil, ErrStorageTimeout
		},
		FetchWindow: 2,
		Logger:      slog.New(slog.NewTextHandler(&logBuf, nil)),
		Post:        func(fn func()) { fn() },
		SpillDir:    t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT v FROM big"})
	defer r.Close()

	snap := wait(t, r)
	cov := SnapshotCoverage(snap)
	if cov.Total != 25_000 || !cov.Sample {
		t.Errorf("jobRestResult fallback after RowsSkipped dropped page.TotalRows: Coverage=%+v, want Total=25000 Sample=true", cov)
	}

	if !reflect.DeepEqual(snap.Warnings, []string{"deprecated udf"}) || !strings.Contains(logBuf.String(), "deprecated udf") {
		t.Errorf("snap.Warnings=%v log=%q, want warning recorded", snap.Warnings, logBuf.String())
	}
}
