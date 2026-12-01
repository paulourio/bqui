package app

import (
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// previewEnds checks a preview finished with want rows and nothing more
// to load.
func previewEnds(t *testing.T, what string, s RunSnapshot, want int64) {
	t.Helper()

	if s.State != RunDone || s.Grid == nil {
		t.Fatalf("%s: %v, %v", what, s.State, s.Err)
	}

	if rows, _, _ := s.Grid.Size(); rows != want || s.More {
		t.Errorf("%s: %d rows (more %v), want %d", what, rows, s.More, want)
	}
}

// Every table preview path stops at the preview size: tabledata.list
// (small rows), the Storage Read API (wide rows) and the LIMIT query
// without Storage. Sizes cross tabledata's 100-row first page and the
// Storage batches of 50 rows; 1 is the minimum.
func TestPreviewStopsAtThePreviewSize(t *testing.T) {
	for _, n := range []int64{1, 50, 128, 150} {
		t.Run(strconv.FormatInt(n, 10), func(t *testing.T) {
			small := &previewMeta{rows: 5000, rowBytes: 200}
			rn := previewRunner(t, small, &countingOpener{rows: 5000, perBlob: 50}, nil)
			rn.SetPreviewRows(int(n))

			s := wait(t, rn.PreviewTable(previewRef, small.table()))
			if s.Source != "rest" {
				t.Fatalf("small rows read %q", s.Source)
			}

			previewEnds(t, "tabledata.list", s, n)

			small.mu.Lock()
			var asked int64
			for _, p := range small.pages {
				asked += p
			}
			small.mu.Unlock()

			if asked != n {
				t.Errorf("tabledata.list asked for %d rows (%v), want %d", asked, small.pages, n)
			}

			wide := &previewMeta{rows: 5000, rowBytes: 64 << 10}
			rn = previewRunner(t, wide, nil, &countingOpener{rows: 5000, perBlob: 50})
			rn.opts.Storage = rn.opts.PreviewStorage
			rn.SetPreviewRows(int(n))

			s = wait(t, rn.PreviewTable(previewRef, wide.table()))
			if s.Source != "storage" {
				t.Fatalf("wide rows read %q (%v)", s.Source, s.Err)
			}

			previewEnds(t, "storage", s, n)

			rn = previewRunner(t, wide, nil, nil) // no Storage: a LIMIT query
			rn.SetPreviewRows(int(n))
			previewEnds(t, "query", wait(t, rn.Preview(bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "events"})), n)
		})
	}
}

// A table with fewer rows than the preview size shows them all (control).
func TestPreviewOfASmallTableShowsEveryRow(t *testing.T) {
	small := &previewMeta{rows: 60, rowBytes: 200}
	rn := previewRunner(t, small, nil, nil)
	rn.opts.Storage = (&countingOpener{rows: 60, perBlob: 50}).open // Storage known: tabledata.list for small rows

	previewEnds(t, "60-row table", wait(t, rn.PreviewTable(previewRef, small.table())), 60)
}

// A view preview asks for the preview size (LIMIT and first page), and
// the setting is clamped to its bounds.
func TestViewPreviewUsesThePreviewSize(t *testing.T) {
	be := &dryRunBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	rn.SetPreviewRows(50)

	s := wait(t, rn.PreviewQuery(viewRef(1), bq.QueryRequest{Project: "p"}, PreviewQueryTimeout))
	if rows, _, _ := s.Grid.Size(); s.State != RunDone || rows > 50 {
		t.Errorf("view preview %v with %d rows", s.State, rows)
	}

	be.mu.Lock()
	sent := be.reqs[0]
	be.mu.Unlock()

	if !strings.HasSuffix(sent.SQL, "LIMIT 50") || sent.MaxInlineRows != 50 {
		t.Errorf("sent %q, first page %d", sent.SQL, sent.MaxInlineRows)
	}

	for _, tc := range []struct{ set, want int64 }{
		{0, results.MinPreviewRows}, {1, 1}, {results.MaxPreviewRows, results.MaxPreviewRows}, {results.MaxPreviewRows + 1, results.MaxPreviewRows},
	} {
		rn.SetPreviewRows(int(tc.set))

		if got := rn.PreviewRows(); got != tc.want {
			t.Errorf("SetPreviewRows(%d): %d, want %d", tc.set, got, tc.want)
		}
	}
}
