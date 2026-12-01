package app

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// previewMeta serves a table's metadata (after delay) and its rows through
// tabledata.list, recording each page's size.
type previewMeta struct {
	FakeBackend

	rows, rowBytes int // table size; rowBytes sets numBytes
	delay          time.Duration
	gets           atomic.Int32

	mu    sync.Mutex
	pages []int64 // maxRows of each ListRowsRaw call
}

func (m *previewMeta) table() *bigquery.Table {
	return &bigquery.Table{
		Type: "TABLE", Schema: FakeOrdersSchema(),
		NumRows: uint64(m.rows), NumBytes: int64(m.rows * m.rowBytes),
	}
}

func (m *previewMeta) GetTable(ctx context.Context, _ bq.TableRef) (*bigquery.Table, error) {
	m.gets.Add(1)

	select {
	case <-time.After(m.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	return m.table(), nil
}

func (m *previewMeta) ListRowsRaw(_ context.Context, _ bq.TableRef, token string, maxRows int64) (*bq.RawPage, error) {
	m.mu.Lock()
	m.pages = append(m.pages, maxRows)
	m.mu.Unlock()

	start := 0
	if token != "" {
		start, _ = strconv.Atoi(token)
	}

	end := min(m.rows, start+int(maxRows))

	raw, err := bq.EncodeRows(fakeOrderRows(start, end-start))
	if err != nil {
		return nil, err
	}

	p := &bq.RawPage{Rows: raw, TotalRows: uint64(m.rows)}
	if end < m.rows {
		p.PageToken = strconv.Itoa(end)
	}

	return p, nil
}

// countingOpener opens fakeStorage sessions after delay and counts them.
type countingOpener struct {
	rows, perBlob int
	delay         time.Duration
	opens         atomic.Int32
}

func (o *countingOpener) open(ctx context.Context, _ bq.TableRef) (StorageSession, error) {
	o.opens.Add(1)

	select {
	case <-time.After(o.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	return fakeStorage{rows: o.rows, perBlob: o.perBlob}, nil
}

func previewRunner(t *testing.T, meta *previewMeta, storage, preview *countingOpener) *Runner {
	t.Helper()

	opts := RunnerOptions{Backend: &FakeBackend{}, Metadata: meta, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()}
	if storage != nil {
		opts.Storage = storage.open
	}

	if preview != nil {
		opts.PreviewStorage = preview.open
	}

	return NewRunner(opts)
}

var previewRef = bq.TableRef{Project: "p", Dataset: "d", Table: "t"}

// Small rows preview over tabledata.list (0.4-0.7 s for a first page live,
// against 1.1-1.3 s for a Storage session and its first batch): a short
// first page for the first screen, then the rest of the window.
func TestPreviewSmallRowsReadTableData(t *testing.T) {
	meta := &previewMeta{rows: 5000, rowBytes: 200}
	storage := &countingOpener{rows: 5000, perBlob: 100}
	rn := previewRunner(t, meta, storage, nil)
	rn.SetPreviewRows(results.MaxPreviewRows) // the window, not the preview size, ends the first load

	r := rn.PreviewTable(previewRef, meta.table())
	s := wait(t, r)

	if s.Err != nil || s.Source != "rest" {
		t.Fatalf("source = %q, err = %v", s.Source, s.Err)
	}

	if rows, _, _ := s.Grid.Size(); rows != PreviewWindow || !s.More {
		t.Fatalf("rows = %d (more %v), want the %d-row window", rows, s.More, PreviewWindow)
	}

	meta.mu.Lock()
	pages := fmt.Sprint(meta.pages)
	meta.mu.Unlock()

	if pages != fmt.Sprint([]int64{previewFirstPage, PreviewWindow - previewFirstPage}) {
		t.Errorf("pages = %s, want a %d-row first page, then the rest of the window", pages, previewFirstPage)
	}

	if meta.gets.Load() != 0 || storage.opens.Load() != 0 {
		t.Errorf("known metadata: %d GetTable, %d Storage sessions", meta.gets.Load(), storage.opens.Load())
	}
}

// Wide rows go to the Storage Read API (tabledata.list sends them at
// ~0.2 MB/s), through the preview opener, and stop after a preview-sized
// byte window.
func TestPreviewWideRowsReadStorageWindow(t *testing.T) {
	const windowBytes = 64 << 10

	meta := &previewMeta{rows: 5000, rowBytes: 64 << 10}
	storage := &countingOpener{rows: 5000, perBlob: 50}
	preview := &countingOpener{rows: 5000, perBlob: 50}

	opts := RunnerOptions{
		Backend: &FakeBackend{}, Metadata: meta, Storage: storage.open, PreviewStorage: preview.open,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(), PreviewWindowBytes: windowBytes,
	}
	rn := NewRunner(opts)
	rn.SetPreviewRows(results.MaxPreviewRows) // the byte window, not the preview size, ends the first load

	r := rn.PreviewTable(previewRef, meta.table())
	s := wait(t, r)

	if s.Err != nil || s.Source != "storage" || preview.opens.Load() != 1 || storage.opens.Load() != 0 {
		t.Fatalf("source %q (err %v); preview opener %d, query opener %d", s.Source, s.Err, preview.opens.Load(), storage.opens.Load())
	}

	r.mu.Lock()
	spilled := r.spill.Bytes()
	r.mu.Unlock()

	if rows, _, _ := s.Grid.Size(); rows >= PreviewWindow || spilled < windowBytes || spilled > 2*windowBytes || !s.More {
		t.Fatalf("window: %d rows, %d bytes (byte window %d)", rows, spilled, windowBytes)
	}

	if meta.gets.Load() != 0 || len(meta.pages) != 0 {
		t.Errorf("%d GetTable, %d tabledata pages", meta.gets.Load(), len(meta.pages))
	}
}

// Without known metadata the table lookup and the session open overlap
// (live: ~0.3 s and ~0.4-0.6 s, one after the other).
func TestPreviewOverlapsMetadataAndSession(t *testing.T) {
	const delay = 200 * time.Millisecond

	meta := &previewMeta{rows: 5000, rowBytes: 64 << 10, delay: delay}
	preview := &countingOpener{rows: 5000, perBlob: 50, delay: delay}
	rn := previewRunner(t, meta, preview, preview)

	start := time.Now()
	s := wait(t, rn.Preview(previewRef))

	if took := time.Since(start); s.Err != nil || took > delay*3/2 {
		t.Fatalf("preview took %v (err %v); lookup and session open (%v each) did not overlap", took, s.Err, delay)
	}

	if meta.gets.Load() != 1 || preview.opens.Load() != 1 {
		t.Errorf("%d GetTable, %d sessions", meta.gets.Load(), preview.opens.Load())
	}
}
