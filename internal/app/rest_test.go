package app

import (
	"context"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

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

	if rows, _, _ := s.Grid.Size(); !s.Truncated || rows != 1000 {
		t.Errorf("truncated = %v at %d rows, want true at the first page", s.Truncated, rows)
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
