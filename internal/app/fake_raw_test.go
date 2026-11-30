package app

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// TestFakeRawRowsMatchEncoded checks that the fake's raw page rows are
// byte for byte the encoding of its generic rows.
func TestFakeRawRowsMatchEncoded(t *testing.T) {
	for _, w := range []struct {
		start, n int
		refunds  bool
	}{{0, 0, false}, {0, 1000, false}, {995, 30, false}, {199_990, 10, false}, {0, 1000, true}, {995, 30, true}} {
		want, err := bq.EncodeRows(fakeOrders(w.start, w.n, w.refunds))
		if err != nil {
			t.Fatal(err)
		}

		if got := appendFakeOrdersJSON(nil, w.start, w.n, w.refunds); !bytes.Equal(got, want) {
			i := 0
			for i < min(len(got), len(want)) && got[i] == want[i] {
				i++
			}

			t.Errorf("rows [%d, %d) refunds %v: differ at byte %d:\n got  %.120s\n want %.120s", w.start, w.start+w.n, w.refunds, i, got[i:], want[i:])
		}
	}
}

// TestFakeRawPageMatchesGeneric checks that ResultPageRaw serves
// ResultPage's page: rows, token and totals.
func TestFakeRawPageMatchesGeneric(t *testing.T) {
	f := &FakeBackend{}
	job := bq.JobRef{JobID: "j"}

	for _, token := range []string{"0/2500", "2000/2500"} {
		page, err := f.ResultPage(t.Context(), job, token, 1000)
		if err != nil {
			t.Fatal(err)
		}

		want, err := bq.RawPageFrom(page)
		if err != nil {
			t.Fatal(err)
		}

		got, err := f.ResultPageRaw(t.Context(), job, token, 1000)
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(got.Rows, want.Rows) || got.PageToken != want.PageToken || got.TotalRows != want.TotalRows ||
			got.JobComplete != want.JobComplete || len(got.Schema.Fields) != len(want.Schema.Fields) {
			t.Errorf("token %q: raw page %q/%d/%v, generic %q/%d/%v", token, got.PageToken, got.TotalRows, got.JobComplete,
				want.PageToken, want.TotalRows, want.JobComplete)
		}
	}

	if _, err := f.ResultPageRaw(t.Context(), job, "x", 10); err == nil {
		t.Error("bad token accepted")
	}
}

// TestRunnerPagesWithoutRawBackend loads the same paged REST result
// through the fake and through a backend that hides ResultPageRaw: the
// runner re-encodes generic pages for the latter, and both grids match.
func TestRunnerPagesWithoutRawBackend(t *testing.T) {
	const rows = 25_000

	be := &FakeBackend{}
	run := func(backend QueryBackend) *Run {
		t.Helper()

		rn := NewRunner(RunnerOptions{Backend: backend, Metadata: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
		r := rn.Start(bq.QueryRequest{SQL: fmt.Sprintf("SELECT order_id, created_at, customer, items, total FROM orders LIMIT %d", rows)})

		t.Cleanup(r.Close)

		if s := wait(t, r); s.Source != "rest" {
			t.Fatalf("source %q (%v)", s.Source, s.Err)
		}

		if n := fetchAll(t, r); n != rows {
			t.Fatalf("rows = %d", n)
		}

		return r
	}

	if _, ok := QueryBackend(be).(rawPager); !ok {
		t.Fatal("the fake serves no raw pages")
	}

	hidden := struct{ QueryBackend }{be}
	if _, ok := QueryBackend(hidden).(rawPager); ok {
		t.Fatal("the wrapper still serves raw pages")
	}

	rg, gg := run(be).Snapshot().Grid, run(hidden).Snapshot().Grid
	_, lines, _ := gg.Size()

	if _, l, _ := rg.Size(); l != lines {
		t.Fatalf("lines: raw %d, generic %d", l, lines)
	}

	for line := range lines {
		rc, _, rerr := rg.LineCells(line, nil)
		gc, _, gerr := gg.LineCells(line, nil)

		if rerr != nil || gerr != nil || !slices.Equal(texts(rg.Columns(), rc), texts(gg.Columns(), gc)) {
			t.Fatalf("line %d: raw %v (%v), generic %v (%v)", line, rc, rerr, gc, gerr)
		}
	}
}

// BenchmarkFakeResultPage serves one 10k-row page as the runner reads it:
// a generic page re-encoded (backends without raw pages) or a raw page.
func BenchmarkFakeResultPage(b *testing.B) {
	f := &FakeBackend{}
	job := bq.JobRef{JobID: "j"}

	b.Run("generic", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			page, err := f.ResultPage(b.Context(), job, "0/10000", 10_000)
			if err == nil {
				_, err = bq.RawPageFrom(page)
			}

			if err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("raw", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			if _, err := f.ResultPageRaw(b.Context(), job, "0/10000", 10_000); err != nil {
				b.Fatal(err)
			}
		}
	})
}
