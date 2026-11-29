package app

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/export"
	"github.com/paulourio/bqui/internal/results"
)

// xlsxSheet reads the exported sheet strictly (any malformed XML fails)
// and returns its row count and the first row's cell texts.
func xlsxSheet(t *testing.T, path string) (rows int, header []string) {
	t.Helper()

	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	rc, err := zr.Open("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()

	d := xml.NewDecoder(rc)
	inText := false

	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return rows, header
		}

		if err != nil {
			t.Fatalf("sheet after %d rows: %v", rows, err)
		}

		switch x := tok.(type) {
		case xml.StartElement:
			if x.Name.Local == "row" {
				rows++
			}

			inText = x.Name.Local == "t" && rows == 1
		case xml.CharData:
			if inText {
				header = append(header, string(x))
			}
		case xml.EndElement:
			inText = false
		}
	}
}

func noPartial(t *testing.T, dir string) {
	t.Helper()

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), partialSuffix) {
			t.Errorf("left behind %s", e.Name())
		}
	}
}

func TestExportXLSXFromGrid(t *testing.T) {
	rn, _ := newTestRunner(t)
	s := wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 300"}))
	dir := t.TempDir()
	path := filepath.Join(dir, "out.xlsx")

	p := runExport(t, rn, ExportSource{Grid: s.Grid}, path, export.XLSX)
	if p.Err != nil || p.Rows != 300 || p.Truncated != nil || p.Bytes == 0 {
		t.Fatalf("xlsx export = %+v", p)
	}

	_, lines, _ := s.Grid.Size()
	if n, header := xlsxSheet(t, path); int64(n) != lines+1 || len(header) < 4 || header[3] != "customer.tier" {
		t.Errorf("sheet has %d rows for %d lines; header %q", n, lines, header)
	}

	noPartial(t, dir)
}

func TestExportXLSXFromStorageAndCancel(t *testing.T) {
	opener := func(context.Context, bq.TableRef) (StorageSession, error) {
		return fakeStorage{rows: 20_000, perBlob: 1000}, nil
	}

	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{}, Metadata: storageMeta{&FakeBackend{}}, Storage: opener,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})
	dir := t.TempDir()
	ref := &bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "events"}
	path := filepath.Join(dir, "events.xlsx")

	p := runExport(t, rn, ExportSource{Table: ref}, path, export.XLSX)
	if p.Err != nil || p.Rows != 20_000 || p.Truncated != nil {
		t.Fatalf("storage export = %+v", p)
	}

	if n, _ := xlsxSheet(t, path); n < 20_001 {
		t.Errorf("sheet has %d rows", n)
	}

	done := make(chan ExportProgress, 1)
	cancel := rn.Export(ExportSource{Table: ref}, filepath.Join(dir, "c.xlsx"), export.XLSX, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done <- p
		}
	})
	cancel()

	if p := <-done; !p.Cancelled {
		t.Errorf("cancelled export = %+v", p)
	}

	if _, err := os.Stat(filepath.Join(dir, "c.xlsx")); !os.IsNotExist(err) {
		t.Error("cancelled export left a file")
	}

	noPartial(t, dir)
}

// Rows of one REPEATED INTEGER field with 10,000 elements take 10,000
// sheet rows each: 104 of them and the header fit in Excel's 1,048,576
// rows, the 105th does not.
const (
	xlsxRowLines  = results.MaxLinesPerRow
	xlsxRowsFit   = 104
	xlsxRowsBatch = 5
)

func xlsxRowSchema() *bigquery.TableSchema {
	return &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "v", Type: "INTEGER", Mode: "REPEATED"}}}
}

func xlsxRows(n int) [][]any {
	elems := make([]any, xlsxRowLines)
	for i := range elems {
		elems[i] = int64(i)
	}

	rows := make([][]any, n)
	for i := range rows {
		rows[i] = []any{elems}
	}

	return rows
}

// xlsxRowSession serves batches of big rows and counts what it yields.
type xlsxRowSession struct {
	batches int
	yields  *atomic.Int32
}

func (s xlsxRowSession) RawBatches(context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(yield func(bqstorage.RawBatch, error) bool) {
		for range s.batches {
			s.yields.Add(1)

			if !yield(bqstorage.RawBatch{Rows: xlsxRowsBatch}, nil) {
				return
			}
		}
	}
}

func (xlsxRowSession) DecodeRows([]results.Field, []byte) ([][]any, error) {
	return xlsxRows(xlsxRowsBatch), nil
}

func (xlsxRowSession) DecodeRecord([]byte) (arrow.RecordBatch, error) {
	return nil, errors.New("no Arrow records")
}

func (xlsxRowSession) Schema() *arrow.Schema { return nil }

func (s xlsxRowSession) EstimatedRows() int64 { return int64(s.batches * xlsxRowsBatch) }

func (xlsxRowSession) EstimatedBytes() int64 { return 0 }

type xlsxRowMeta struct{ *FakeBackend }

func (xlsxRowMeta) GetTable(context.Context, bq.TableRef) (*bigquery.Table, error) {
	return &bigquery.Table{Type: "TABLE", Schema: xlsxRowSchema()}, nil
}

func TestExportXLSXRowLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a full sheet")
	}

	check := func(t *testing.T, rn *Runner, src ExportSource) {
		t.Helper()

		dir := t.TempDir()
		path := filepath.Join(dir, "big.xlsx")
		p := runExport(t, rn, src, path, export.XLSX)

		var sf *export.SheetFullError
		if p.Err != nil || !errors.As(p.Truncated, &sf) || p.Rows != xlsxRowsFit {
			t.Fatalf("export at the row limit = %+v", p)
		}

		if n, _ := xlsxSheet(t, path); n != xlsxRowsFit*xlsxRowLines+1 {
			t.Errorf("sheet has %d rows, want %d", n, xlsxRowsFit*xlsxRowLines+1)
		}

		noPartial(t, dir)
	}

	t.Run("grid", func(t *testing.T) {
		rn, _ := newTestRunner(t)
		m := &results.MemoryStore{}
		g := results.NewGrid(results.FieldsFromREST(xlsxRowSchema().Fields), m)
		results.AppendRows(g, m, xlsxRows(xlsxRowsFit+1))
		g.Finish(nil)

		check(t, rn, ExportSource{Grid: g})

		// A failure after the sheet filled up (here the rename, onto a
		// folder) reports Err alone: the file is removed.
		dir := t.TempDir()
		target := filepath.Join(dir, "taken.xlsx")
		if err := os.Mkdir(target, 0o750); err != nil {
			t.Fatal(err)
		}

		p := runExport(t, rn, ExportSource{Grid: g}, target, export.XLSX)
		if p.Err == nil || p.Truncated != nil {
			t.Errorf("failed export after a full sheet = Err %v, Truncated %v", p.Err, p.Truncated)
		}

		noPartial(t, dir)
	})

	t.Run("storage", func(t *testing.T) {
		yields := &atomic.Int32{}
		const batches = 30 // the 21st batch fills the sheet

		opener := func(context.Context, bq.TableRef) (StorageSession, error) {
			return xlsxRowSession{batches: batches, yields: yields}, nil
		}

		rn := NewRunner(RunnerOptions{
			Backend: &FakeBackend{}, Metadata: xlsxRowMeta{&FakeBackend{}}, Storage: opener,
			Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		check(t, rn, ExportSource{Table: &bq.TableRef{Project: FakeProject, Dataset: "d", Table: "big"}})

		if n := yields.Load(); n != (xlsxRowsFit/xlsxRowsBatch)+1 {
			t.Errorf("session yielded %d of %d batches; reading should stop at the full sheet", n, batches)
		}
	})
}
