package app

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// TestRESTFirstPageNotRetained checks the published result drops the
// first page's generic JSON rows, for inline and paged results alike.
func TestRESTFirstPageNotRetained(t *testing.T) {
	rn, _ := newTestRunner(t)

	for _, sql := range []string{"SELECT * FROM orders LIMIT 25", "SELECT * FROM orders LIMIT 25000"} {
		r := rn.Start(bq.QueryRequest{SQL: sql})
		s := wait(t, r)

		if s.State != RunDone || s.Result == nil || s.Grid == nil {
			t.Fatalf("%s: snapshot = %+v", sql, s)
		}

		if s.Result.Rows != nil {
			t.Errorf("%s: Result.Rows keeps %d first-page rows", sql, len(s.Result.Rows))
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
