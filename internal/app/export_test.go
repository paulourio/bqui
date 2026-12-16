package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/export"
	"github.com/paulourio/bqui/internal/results"
)

func runExport(t *testing.T, rn *Runner, src ExportSource, path string, f export.Format) ExportProgress {
	t.Helper()

	done := make(chan ExportProgress, 1)
	rn.Export(src, path, f, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done <- p
		}
	})

	select {
	case p := <-done:
		return p
	case <-time.After(20 * time.Second):
		t.Fatal("export did not finish")
	}

	return ExportProgress{}
}

func TestExportFromGrid(t *testing.T) {
	rn, _ := newTestRunner(t)
	s := wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 300"}))
	dir := t.TempDir()

	p := runExport(t, rn, ExportSource{Grid: s.Grid}, filepath.Join(dir, "out.csv"), export.CSV)
	if p.Err != nil || p.Rows != 300 || p.Bytes == 0 {
		t.Fatalf("csv export = %+v", p)
	}

	f, _ := os.Open(filepath.Join(dir, "out.csv"))
	defer f.Close()

	recs, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	_, lines, _ := s.Grid.Size()
	if int64(len(recs)) != lines+1 || recs[0][3] != "customer.tier" {
		t.Fatalf("csv has %d records for %d lines; header %q", len(recs), lines, recs[0])
	}

	p = runExport(t, rn, ExportSource{Grid: s.Grid}, filepath.Join(dir, "out.ndjson"), export.NDJSON)
	if p.Err != nil {
		t.Fatal(p.Err)
	}

	b, _ := os.ReadFile(filepath.Join(dir, "out.ndjson"))
	if n := strings.Count(string(b), "\n"); n != 300 {
		t.Errorf("ndjson lines = %d", n)
	}

	// Columnar formats need storage; nothing is left behind on failure.
	p = runExport(t, rn, ExportSource{Grid: s.Grid}, filepath.Join(dir, "out.parquet"), export.Parquet)
	if !errors.Is(p.Err, export.ErrColumnar) {
		t.Errorf("parquet from grid: %v", p.Err)
	}

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), partialSuffix) || e.Name() == "out.parquet" {
			t.Errorf("left behind %s", e.Name())
		}
	}
}

func TestExportFromStorageAndCancel(t *testing.T) {
	opener := func(context.Context, bq.TableRef) (StorageSession, error) {
		return fakeStorage{rows: 20_000, perBlob: 1000}, nil
	}

	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{}, Metadata: storageMeta{&FakeBackend{}}, Storage: opener,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})
	dir := t.TempDir()
	ref := &bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "events"}

	p := runExport(t, rn, ExportSource{Table: ref}, filepath.Join(dir, "events.ndjson"), export.NDJSON)
	if p.Err != nil || p.Rows != 20_000 || p.EstRows != 20_000 {
		t.Fatalf("storage export = %+v", p)
	}

	// Cancel immediately: no file, no partial.
	done := make(chan ExportProgress, 1)
	cancel := rn.Export(ExportSource{Table: ref}, filepath.Join(dir, "c.csv"), export.CSV, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done <- p
		}
	})
	cancel()

	if p := <-done; !p.Cancelled {
		t.Errorf("cancelled export = %+v", p)
	}

	if _, err := os.Stat(filepath.Join(dir, "c.csv")); !os.IsNotExist(err) {
		t.Error("cancelled export left a file")
	}
}

// storageMeta serves the fake orders schema for any table.
type storageMeta struct{ *FakeBackend }

func (storageMeta) GetTable(context.Context, bq.TableRef) (*bigquery.Table, error) {
	return &bigquery.Table{Type: "TABLE", Schema: FakeOrdersSchema()}, nil
}

// TestExportConcurrentSameTargetIsolatedPartials verifies P2-10: two
// concurrent exports targeting the same destination file stage into
// distinct temporary partial files so cancelling export #1 cannot unlink
// export #2's staged file.
func TestExportConcurrentSameTargetIsolatedPartials(t *testing.T) {
	rn, _ := newTestRunner(t)
	s := wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 50"}))
	dir := t.TempDir()
	dst := filepath.Join(dir, "shared.ndjson")

	tmps := make(chan string, 2)
	release1 := make(chan struct{})
	release2 := make(chan struct{})
	call := 0
	rn.SetExportGate(func(_ context.Context, tmp string) error {
		rn.mu.Lock()
		call++
		n := call
		rn.mu.Unlock()

		tmps <- tmp
		if n == 1 {
			<-release1
		} else {
			<-release2
		}

		return nil
	})
	defer rn.SetExportGate(nil)

	done1 := make(chan ExportProgress, 1)
	cancel1 := rn.Export(ExportSource{Grid: s.Grid}, dst, export.NDJSON, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done1 <- p
		}
	})

	tmp1 := <-tmps

	done2 := make(chan ExportProgress, 1)
	rn.Export(ExportSource{Grid: s.Grid}, dst, export.NDJSON, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done2 <- p
		}
	})

	tmp2 := <-tmps

	if tmp1 == tmp2 {
		t.Fatalf("concurrent exports reused the same partial path %q", tmp1)
	}

	// Cancel export #1 and let it clean up its own partial file while #2 is still staged.
	cancel1()
	close(release1)

	if p1 := <-done1; !p1.Cancelled {
		t.Fatalf("export #1 = %+v, want cancelled", p1)
	}

	// Export #2's partial file must still exist and rename cleanly.
	close(release2)

	if p2 := <-done2; p2.Err != nil || p2.Cancelled || p2.Rows != 50 {
		t.Fatalf("export #2 = %+v, want 50 rows with no error", p2)
	}

	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Count(string(b), "\n"); got != 50 {
		t.Fatalf("dst has %d lines, want 50", got)
	}

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), partialSuffix) {
			t.Errorf("left behind partial file %q", e.Name())
		}
	}
}

// Hold the last progress report until a newer export has published.
func TestCancelAtFinalBatch(t *testing.T) {
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	first := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 5"})
	defer first.Close()
	old := wait(t, first)
	second := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 7"})
	defer second.Close()
	next := wait(t, second)
	dst := filepath.Join(t.TempDir(), "shared.ndjson")
	reached, release := make(chan struct{}), make(chan struct{})
	done := make(chan ExportProgress, 1)
	cancel := rn.Export(ExportSource{Grid: old.Grid}, dst, export.NDJSON, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done <- p
			return
		}
		if p.Rows == 5 {
			select {
			case <-reached:
				return
			default:
				close(reached)
				<-release
			}
		}
	})
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("export did not report its final batch")
	}
	cancel()
	p2 := runExport(t, rn, ExportSource{Grid: next.Grid}, dst, export.NDJSON)
	close(release)
	p1 := waitExport(t, done)
	if p2.Err != nil || p2.Rows != 7 {
		t.Fatal("new export failed", p2)
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 7 || !p1.Cancelled {
		t.Errorf("first export cancelled=%t error=%v, replacement wrote %d rows, disk now holds %d", p1.Cancelled, p1.Err, p2.Rows, n)
	}
}

func TestExportXLSXTallFirstRowPreservesExistingFile(t *testing.T) {
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	fields := []results.Field{{Name: "items", Type: results.TypeString, Repeated: true}}
	items := make([]any, export.MaxSheetRows)
	for i := range items {
		items[i] = "v"
	}

	ms := &results.MemoryStore{}
	grid := results.NewGrid(fields, ms)
	defer grid.Release()

	results.AppendRows(grid, ms, [][]any{{items}})
	grid.Finish(nil)

	dir := t.TempDir()
	dst := filepath.Join(dir, "existing.xlsx")
	sentinel := []byte("precious-existing-xlsx-content")
	if err := os.WriteFile(dst, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	p := runExport(t, rn, ExportSource{Grid: grid}, dst, export.XLSX)
	after, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}

	if p.Err == nil || p.Truncated != nil || !bytes.Equal(after, sentinel) {
		t.Errorf("XLSX export of unexportable 1-row grid: Err=%v Rows=%d Truncated=%v preserved=%v",
			p.Err, p.Rows, p.Truncated, bytes.Equal(after, sentinel))
	}

	noPartial(t, dir)

	// Control: when an earlier row fits on the sheet and row 1 expands to
	// MaxSheetRows lines, the export truncates cleanly and publishes row 0.
	ms2 := &results.MemoryStore{}
	grid2 := results.NewGrid(fields, ms2)
	defer grid2.Release()

	results.AppendRows(grid2, ms2, [][]any{{[]any{"keep-a", "keep-b"}}, {items}})
	grid2.Finish(nil)

	truncDst := filepath.Join(dir, "partial-published.xlsx")
	p2 := runExport(t, rn, ExportSource{Grid: grid2}, truncDst, export.XLSX)
	var sf *export.SheetFullError
	if p2.Err != nil || p2.Rows != 1 || !errors.As(p2.Truncated, &sf) {
		t.Fatalf("2-row XLSX with tall second row: %+v, want Rows=1 Truncated=SheetFullError", p2)
	}

	if n, _ := xlsxSheet(t, truncDst); n != 3 {
		t.Errorf("published truncated XLSX has %d sheet rows, want 3 (header + 2 lines)", n)
	}

	noPartial(t, dir)
}

func TestExportReplacementThroughSymlink(t *testing.T) {
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	first := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 5"})
	defer first.Close()
	old := wait(t, first)

	second := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 7"})
	defer second.Close()
	next := wait(t, second)

	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}

	entered1, release1 := make(chan struct{}), make(chan struct{})
	call := 0
	rn.SetExportGate(func(_ context.Context, _ string) error {
		rn.mu.Lock()
		call++
		n := call
		rn.mu.Unlock()
		if n == 1 {
			close(entered1)
			<-release1
		}
		return nil
	})
	defer rn.SetExportGate(nil)

	done1 := make(chan ExportProgress, 1)
	rn.Export(ExportSource{Grid: old.Grid}, filepath.Join(linkDir, "shared.ndjson"), export.NDJSON, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done1 <- p
		}
	})
	<-entered1

	p2 := runExport(t, rn, ExportSource{Grid: next.Grid}, filepath.Join(realDir, "shared.ndjson"), export.NDJSON)
	if p2.Err != nil || p2.Rows != 7 {
		t.Fatalf("replacement export failed: %+v", p2)
	}

	close(release1)
	p1 := waitExport(t, done1)

	b, err := os.ReadFile(filepath.Join(realDir, "shared.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(b), "\n"); lines != 7 || !p1.Cancelled {
		t.Errorf("stale export via symlink was not superseded: p1.Cancelled=%v p1.Err=%v, disk holds %d rows (want 7)",
			p1.Cancelled, p1.Err, lines)
	}

	exportSlotsMu.Lock()
	leftover := len(exportSlots)
	exportSlotsMu.Unlock()
	if leftover != 0 {
		t.Errorf("exportSlots retained %d entries after completion, want 0", leftover)
	}
}

type driftedStorageSession struct {
	schema  *arrow.Schema
	batches int
	estRows int64
}

func (d driftedStorageSession) Schema() *arrow.Schema { return d.schema }
func (d driftedStorageSession) EstimatedRows() int64  { return d.estRows }
func (d driftedStorageSession) EstimatedBytes() int64 { return 64 }

func (d driftedStorageSession) RawBatches(context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(yield func(bqstorage.RawBatch, error) bool) {
		for range d.batches {
			if !yield(bqstorage.RawBatch{Rows: 1, Data: []byte("batch")}, nil) {
				return
			}
		}
	}
}

func (d driftedStorageSession) DecodeRecord([]byte) (arrow.RecordBatch, error) {
	b := array.NewRecordBuilder(memory.DefaultAllocator, d.schema)
	defer b.Release()
	b.Field(0).(*array.StringBuilder).Append("actually-right")
	b.Field(1).(*array.Int64Builder).Append(42)
	return b.NewRecordBatch(), nil
}

func (d driftedStorageSession) DecodeRows(fields []results.Field, raw []byte) ([][]any, error) {
	rec, err := d.DecodeRecord(raw)
	if err != nil {
		return nil, err
	}
	defer rec.Release()
	return results.RowsFromRecord(fields, rec)
}

type fixedSchemaMeta struct {
	FakeBackend
	numRows uint64
}

func (m *fixedSchemaMeta) GetTable(context.Context, bq.TableRef) (*bigquery.Table, error) {
	return &bigquery.Table{
		Type:    "TABLE",
		NumRows: m.numRows,
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "left", Type: "INT64"},
			{Name: "right", Type: "STRING"},
		}},
	}, nil
}

func TestParquetAndEmptyStorageExportRejectSchemaDrift(t *testing.T) {
	driftedArrow := arrow.NewSchema([]arrow.Field{
		{Name: "right", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "left", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	}, nil)

	t.Run("parquet", func(t *testing.T) {
		rn := NewRunner(RunnerOptions{
			Backend:  &FakeBackend{},
			Metadata: &fixedSchemaMeta{numRows: 1},
			Storage: func(context.Context, bq.TableRef) (StorageSession, error) {
				return driftedStorageSession{schema: driftedArrow, batches: 1, estRows: 1}, nil
			},
			Post:     func(fn func()) { fn() },
			SpillDir: t.TempDir(),
		})
		ref := &bq.TableRef{Project: "p", Dataset: "d", Table: "t"}
		p := runExport(t, rn, ExportSource{Table: ref}, filepath.Join(t.TempDir(), "out.parquet"), export.Parquet)
		if !errors.Is(p.Err, results.ErrArrowMismatch) {
			t.Errorf("Parquet export with drifted Storage schema: Err=%v Rows=%d, want ErrArrowMismatch", p.Err, p.Rows)
		}
	})

	t.Run("zero-batch-csv-and-preview", func(t *testing.T) {
		rn := NewRunner(RunnerOptions{
			Backend:  &FakeBackend{},
			Metadata: &fixedSchemaMeta{numRows: 0},
			Storage: func(context.Context, bq.TableRef) (StorageSession, error) {
				return driftedStorageSession{schema: driftedArrow, batches: 0, estRows: 0}, nil
			},
			Post:     func(fn func()) { fn() },
			SpillDir: t.TempDir(),
		})
		ref := bq.TableRef{Project: "p", Dataset: "d", Table: "t"}

		pCSV := runExport(t, rn, ExportSource{Table: &ref}, filepath.Join(t.TempDir(), "empty.csv"), export.CSV)
		if !errors.Is(pCSV.Err, results.ErrArrowMismatch) {
			t.Errorf("0-batch CSV export with drifted Storage schema: Err=%v, want ErrArrowMismatch", pCSV.Err)
		}

		preview := rn.Preview(ref)
		defer preview.Close()
		snap := wait(t, preview)
		if snap.State != RunFailed || !errors.Is(snap.Err, results.ErrArrowMismatch) {
			t.Errorf("0-batch Preview with drifted Storage schema: State=%s Err=%v, want RunFailed ErrArrowMismatch", snap.State, snap.Err)
		}
	})
}
