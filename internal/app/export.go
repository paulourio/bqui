package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/export"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// ExportSource is what to export: a table through the Storage Read API
// (any format), or a grid (row formats only). Run, when set, names the
// grid by its run: Export holds the run (Run.Hold) for as long as it
// reads, so the export finishes even when the run is replaced and
// closed meanwhile. Grid alone suits grids nothing closes.
type ExportSource struct {
	Table *bq.TableRef
	Grid  *results.Grid
	Run   *Run
}

// Coverage tells how much of a result an export or copy of its loaded
// rows covers: Loaded rows of Total (0: unknown). Sample is true when
// rows remain that the copy or export does not hold.
type Coverage struct {
	Loaded, Total int64
	Sample        bool
}

// RunExportSource returns how to export r's results, the file name to
// suggest and how much of the result the export covers: the result
// table through the Storage Read API when storage is available and the
// run has one (all rows), else the grid's loaded rows, read under a hold
// on r. A nil r gives an empty source.
func RunExportSource(r *Run, storage bool) (ExportSource, string, Coverage) {
	if r == nil {
		return ExportSource{}, "results", Coverage{}
	}

	snap := r.Snapshot()
	name := "results"

	if snap.Job != nil {
		name = snap.Job.JobID
	}

	if snap.ResultTable != nil && storage {
		return ExportSource{Table: snap.ResultTable}, name, Coverage{Loaded: snap.TotalRows, Total: snap.TotalRows}
	}

	if snap.Grid == nil {
		return ExportSource{}, name, Coverage{}
	}

	return ExportSource{Run: r}, name, SnapshotCoverage(snap)
}

// SnapshotCoverage is the coverage of a snapshot's loaded rows: a sample
// while rows remain on the server or still load.
func SnapshotCoverage(snap RunSnapshot) Coverage {
	if snap.Grid == nil {
		return Coverage{}
	}

	loaded, _, complete := snap.Grid.Size()

	return Coverage{
		Loaded: loaded, Total: snap.TotalRows,
		Sample: snap.Truncated || snap.FetchErr != nil || snap.More || snap.LoadingMore || !complete || snap.TotalRows > loaded,
	}
}

// ExportProgress reports an export (delivered on the UI thread).
type ExportProgress struct {
	Path       string
	Rows       int64
	Bytes      int64
	EstRows    int64
	Elapsed    time.Duration
	Done       bool
	Err        error
	Cancelled  bool
	ScannedEst int64 // Storage Read API bytes (pricing hint)
	// Truncated is non-nil when a format limit ended the export early
	// (XLSX: *export.SheetFullError at Excel's row limit or the sheet
	// size cap). The file is complete and valid; Rows counts the rows it
	// holds. A final update with Err or Cancelled set never carries
	// Truncated: the export failed and its file was removed, so Err wins.
	Truncated error
}

// ErrNoSpace is returned when the destination volume is clearly too small.
var ErrNoSpace = errors.New("app: not enough free disk space")

const (
	exportBuffer  = 1 << 20
	exportChunk   = 1000
	exportUpdates = 200 * time.Millisecond
	partialSuffix = ".partial"
)

// Export writes src to path in format f. It returns a cancel function;
// progress is posted to the UI thread until a final update with Done set.
// A src.Run is held before Export returns, so call it before anything
// may close that run; when the run is already closed (or held too often)
// the final update carries the Hold error and no file is written.
func (rn *Runner) Export(src ExportSource, path string, f export.Format, opts export.Options, progress func(ExportProgress)) func() {
	release := func() {}

	if src.Run != nil {
		rel, err := src.Run.Hold()
		if err != nil {
			p := ExportProgress{Path: path, Done: true, Err: err}
			rn.opts.Post(func() { progress(p) })

			return func() {}
		}

		release, src.Grid = rel, src.Run.Snapshot().Grid
	}

	ctx, cancel := context.WithCancel(context.Background())
	key := exportPathKey(path)
	ex := &exporter{
		cancel: cancel, rn: rn, src: src, path: path, key: key,
		format: f, opts: opts, progress: progress, started: time.Now(),
	}

	slot, prev := acquireExportSlot(key, ex)
	ex.slot = slot
	if prev != nil {
		prev.cancel()
	}

	go func() {
		defer releaseExportSlot(key, slot, ex)
		err := ex.run(ctx)
		release()
		ex.mu.Lock()
		p := ex.p
		ex.mu.Unlock()

		p.Done, p.Elapsed = true, time.Since(ex.started)
		p.Cancelled = errors.Is(err, context.Canceled) || ctx.Err() != nil && err != nil

		if !p.Cancelled {
			p.Err = err
		}

		if err != nil {
			p.Truncated = nil // the file is gone; only the failure counts
		}

		rn.opts.Post(func() { progress(p) })
	}()

	return cancel
}

// Different windows can export through different runners. A replacement
// cancels its predecessor across runners using a per-destination slot keyed by
// canonical path, so renames to unrelated files never block one another and
// inactive entries leave the map immediately.
type exportSlot struct {
	pubMu   sync.Mutex
	current *exporter
	refs    int
}

var (
	exportSlotsMu sync.Mutex
	exportSlots   = map[string]*exportSlot{}
)

func exportPathKey(path string) string {
	canon := store.CanonicalPath(path)
	if runtime.GOOS == "darwin" {
		return strings.ToLower(canon)
	}

	return canon
}

func acquireExportSlot(key string, ex *exporter) (*exportSlot, *exporter) {
	exportSlotsMu.Lock()
	slot := exportSlots[key]
	if slot == nil {
		slot = &exportSlot{}
		exportSlots[key] = slot
	}

	prev := slot.current
	slot.current = ex
	slot.refs++
	exportSlotsMu.Unlock()

	return slot, prev
}

func releaseExportSlot(key string, slot *exportSlot, ex *exporter) {
	exportSlotsMu.Lock()
	if slot.current == ex {
		slot.current = nil
	}

	slot.refs--
	if slot.refs == 0 {
		delete(exportSlots, key)
	}
	exportSlotsMu.Unlock()
}

type exporter struct {
	cancel   context.CancelFunc
	rn       *Runner
	src      ExportSource
	path     string
	key      string
	slot     *exportSlot
	format   export.Format
	opts     export.Options
	progress func(ExportProgress)
	started  time.Time

	mu       sync.Mutex
	p        ExportProgress
	lastPost time.Time
}

func (ex *exporter) report(rows, bytes int64) {
	ex.mu.Lock()
	ex.p.Rows += rows
	ex.p.Bytes = bytes
	ex.p.Elapsed = time.Since(ex.started)
	p := ex.p
	post := time.Since(ex.lastPost) >= exportUpdates

	if post {
		ex.lastPost = time.Now()
	}
	ex.mu.Unlock()

	if post {
		ex.rn.opts.Post(func() { ex.progress(p) })
	}
}

func (ex *exporter) run(ctx context.Context) (err error) {
	ex.p.Path = ex.path

	f, err := os.CreateTemp(filepath.Dir(ex.path), "."+filepath.Base(ex.path)+".*"+partialSuffix)
	if err != nil {
		return fmt.Errorf("app: export: %w", err)
	}

	tmp := f.Name()

	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()

	if gate := ex.rn.exportGate.Load(); gate != nil {
		if err = (*gate)(ctx, tmp); err != nil {
			return err
		}
	}

	cw := &countingWriter{w: bufio.NewWriterSize(f, exportBuffer)}

	switch {
	case ex.src.Table != nil && ex.rn.opts.Storage != nil:
		err = ex.fromStorage(ctx, cw)
	case ex.src.Grid != nil:
		err = ex.fromGrid(ctx, cw)
	default:
		err = errors.New("app: nothing to export (results have no destination table)")
	}

	if err != nil {
		return err
	}

	if err = cw.w.Flush(); err != nil {
		return fmt.Errorf("app: export: %w", err)
	}

	if err = f.Close(); err != nil {
		return fmt.Errorf("app: export: %w", err)
	}

	if err = ex.publish(ctx, tmp); err != nil {
		return fmt.Errorf("app: export: %w", err)
	}

	ex.report(0, cw.n)

	return nil
}

// publish commits at the final cancellation check under the destination's
// publication lock. A replacement started after that point can only rename
// its file after this one.
func (ex *exporter) publish(ctx context.Context, tmp string) error {
	ex.slot.pubMu.Lock()
	defer ex.slot.pubMu.Unlock()

	exportSlotsMu.Lock()
	active := ex.slot.current == ex
	exportSlotsMu.Unlock()

	if !active || ctx.Err() != nil {
		return context.Canceled
	}

	return os.Rename(tmp, ex.path)
}

func (ex *exporter) fromStorage(ctx context.Context, cw *countingWriter) error {
	fields, sess, err := ex.openTable(ctx)
	if err != nil {
		return err
	}

	if ex.format.Columnar() {
		return ex.writeRecords(ctx, cw, sess)
	}

	return ex.writeRows(ctx, cw, sess, fields)
}

// openTable checks the table and opens a read session.
func (ex *exporter) openTable(ctx context.Context) ([]results.Field, StorageSession, error) {
	if ex.rn.opts.Metadata == nil {
		return nil, nil, errors.New("app: export needs table metadata")
	}

	t, err := ex.rn.opts.Metadata.GetTable(ctx, *ex.src.Table)
	if err != nil {
		return nil, nil, err
	}

	if t.Type == "VIEW" || t.Type == "MATERIALIZED_VIEW" {
		return nil, nil, fmt.Errorf("cannot export a %s directly; query it and export the results", lowerType(t.Type))
	}

	if !hasColumns(t) {
		return nil, nil, fmt.Errorf("%w: %s", ErrNoColumns, *ex.src.Table)
	}

	sess, err := ex.rn.opts.Storage(ctx, *ex.src.Table)
	if err != nil {
		return nil, nil, err
	}

	fields := results.FieldsFromREST(t.Schema.Fields)
	if sc := sess.Schema(); sc != nil {
		if err := results.CheckArrowSchema(fields, sc); err != nil {
			return nil, nil, err
		}
	}

	ex.mu.Lock()
	ex.p.EstRows, ex.p.ScannedEst = sess.EstimatedRows(), sess.EstimatedBytes()
	ex.mu.Unlock()

	if err := checkSpace(filepath.Dir(ex.path), sess.EstimatedBytes()); err != nil {
		return nil, nil, err
	}

	return fields, sess, nil
}

// writeRecords streams Arrow records into Parquet or Arrow IPC.
func (ex *exporter) writeRecords(ctx context.Context, cw *countingWriter, sess StorageSession) error {
	rw, err := export.NewRecordWriter(cw, ex.format, sess.Schema())
	if err != nil {
		return err
	}

	for b, berr := range sess.RawBatches(ctx) {
		if berr != nil {
			return berr
		}

		rec, derr := sess.DecodeRecord(b.Data)
		if derr != nil {
			return derr
		}

		werr := rw.Write(rec)
		n := rec.NumRows()
		rec.Release()

		if werr != nil {
			return werr
		}

		ex.report(n, cw.n)
	}

	return rw.Close()
}

// writeRows streams decoded rows into CSV, NDJSON or XLSX.
func (ex *exporter) writeRows(ctx context.Context, cw *countingWriter, sess StorageSession, fields []results.Field) error {
	rw, err := export.NewRowWriter(cw, ex.format, fields, ex.opts)
	if err != nil {
		return err
	}

	for b, berr := range sess.RawBatches(ctx) {
		if berr != nil {
			return berr
		}

		rows, derr := sess.DecodeRows(fields, b.Data)
		if derr != nil {
			return derr
		}

		full, werr := ex.writeBatch(rw, rows, cw)
		if werr != nil {
			return werr
		}

		if full {
			break // cancels and drains the read streams
		}
	}

	return rw.Close()
}

// writeBatch writes rows and reports them. full is true when the
// writer's sheet filled up: the rows that fit are reported, Truncated is
// set, and the caller stops reading and closes the writer.
func (ex *exporter) writeBatch(rw export.RowWriter, rows [][]any, cw *countingWriter) (full bool, err error) {
	err = rw.WriteRows(rows)

	if sf, ok := errors.AsType[*export.SheetFullError](err); ok {
		if ex.p.Rows+int64(sf.Rows) == 0 {
			return false, fmt.Errorf("app: export: first row exceeds sheet limit (%s)", sf.Limit)
		}

		ex.mu.Lock()
		ex.p.Truncated = sf
		ex.mu.Unlock()
		ex.report(int64(sf.Rows), cw.n)

		return true, nil
	}

	if err != nil {
		return false, err
	}

	ex.report(int64(len(rows)), cw.n)

	return false, nil
}

func (ex *exporter) fromGrid(ctx context.Context, cw *countingWriter) error {
	if ex.format.Columnar() {
		return export.ErrColumnar
	}

	g := ex.src.Grid
	total, _, _ := g.Size()

	ex.mu.Lock()
	ex.p.EstRows = total
	ex.mu.Unlock()

	rw, err := export.NewRowWriter(cw, ex.format, g.Fields(), ex.opts)
	if err != nil {
		return err
	}

	batch := make([][]any, 0, exportChunk)

	for i := range total {
		if err := ctx.Err(); err != nil {
			return err
		}

		row, err := g.Row(i)
		if err != nil {
			return err
		}

		batch = append(batch, row)

		if len(batch) == exportChunk || i == total-1 {
			full, err := ex.writeBatch(rw, batch, cw)
			if err != nil {
				return err
			}

			if full {
				break
			}

			batch = batch[:0]
		}
	}

	return rw.Close()
}

type countingWriter struct {
	w *bufio.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)

	return n, err
}

// checkSpace fails when the volume has less free space than the estimate.
func checkSpace(dir string, need int64) error {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return nil //nolint:nilerr // best effort: unknown free space does not block exports
	}

	free := int64(st.Bavail) * int64(st.Bsize) //nolint:gosec,unconvert,nolintlint // field widths differ by OS (uint32 on macOS, int64 on Linux)
	if need > 0 && free < need {
		return fmt.Errorf("%w: need about %s, %s free", ErrNoSpace, Bytes(need), Bytes(free))
	}

	return nil
}

// StorageReadUSD estimates Storage Read API cost (on-demand, per TiB read).
func StorageReadUSD(bytes int64) float64 {
	const pricePerTiB = 1.10

	return float64(bytes) / (1 << 40) * pricePerTiB
}
