package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/export"
)

// columnlessMeta serves one table's metadata for any reference.
type columnlessMeta struct {
	FakeBackend

	t *bigquery.Table
}

func (m *columnlessMeta) GetTable(context.Context, bq.TableRef) (*bigquery.Table, error) {
	return m.t, nil
}

// emptyTableRef is a real public table with no rows and no schema field
// (checked against the API on 2026-11-28); the fake backend serves it.
var emptyTableRef = bq.TableRef{
	Project: "bigquery-public-data", Dataset: "america_health_rankings", Table: "america_health_rankings",
}

// A preview of a table without columns ends as a neutral note, on every
// path: with or without Storage, with or without known metadata.
func TestPreviewTableWithoutColumns(t *testing.T) {
	empty := &bigquery.Table{Type: "TABLE"}
	noFields := &bigquery.Table{Type: "TABLE", NumRows: 5, Schema: &bigquery.TableSchema{}}

	cases := []struct {
		name    string
		storage bool
		meta    Backend
		known   *bigquery.Table
		ref     bq.TableRef
		note    string
	}{
		{"storage, metadata passed", true, &columnlessMeta{t: empty}, empty, previewRef, NoteEmptyNoSchema},
		{"storage, metadata looked up", true, &columnlessMeta{t: empty}, nil, previewRef, NoteEmptyNoSchema},
		{"storage, empty fields", true, &columnlessMeta{t: noFields}, noFields, previewRef, NoteNoSchema},
		{"fallback, metadata passed", false, &columnlessMeta{t: empty}, empty, previewRef, NoteEmptyNoSchema},
		{"fallback, fake fixture", false, &FakeBackend{}, nil, emptyTableRef, NoteEmptyNoSchema},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			opener := &countingOpener{rows: 10, perBlob: 10}
			opts := RunnerOptions{Backend: &FakeBackend{}, Metadata: c.meta, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()}

			if c.storage {
				opts.Storage, opts.PreviewStorage = opener.open, opener.open
			}

			s := wait(t, NewRunner(opts).PreviewTable(c.ref, c.known))

			if s.State != RunDone || s.Err != nil {
				t.Fatalf("state %v, err %v; want done", s.State, s.Err)
			}

			if s.Grid != nil || s.ResultTable != nil || s.Note != c.note {
				t.Errorf("grid %v, result table %v, note %q; want no rows and %q", s.Grid != nil, s.ResultTable, s.Note, c.note)
			}
		})
	}
}

// Exporting a table without columns fails with ErrNoColumns before any
// read session opens.
func TestExportTableWithoutColumns(t *testing.T) {
	opener := &countingOpener{rows: 10, perBlob: 10}
	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{}, Metadata: &FakeBackend{}, Storage: opener.open,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	ref := emptyTableRef
	p := runExport(t, rn, ExportSource{Table: &ref}, filepath.Join(t.TempDir(), "out.csv"), export.CSV)

	if !errors.Is(p.Err, ErrNoColumns) {
		t.Fatalf("export error = %v, want ErrNoColumns", p.Err)
	}

	if n := opener.opens.Load(); n != 0 {
		t.Errorf("%d read sessions opened", n)
	}
}
