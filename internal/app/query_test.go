package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

type recorder struct {
	mu      sync.Mutex
	updates int
	states  []RunState
}

func (r *recorder) onUpdate(run *Run) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.updates++

	s := run.Snapshot().State
	if len(r.states) == 0 || r.states[len(r.states)-1] != s {
		r.states = append(r.states, s)
	}
}

func newTestRunner(t *testing.T) (*Runner, *recorder) {
	t.Helper()

	rec := &recorder{}
	rn := NewRunner(RunnerOptions{
		Backend:  &FakeBackend{},
		Metadata: &FakeBackend{},
		Post:     func(fn func()) { fn() },
		OnUpdate: rec.onUpdate,
		SpillDir: t.TempDir(),
	})

	return rn, rec
}

func wait(t *testing.T, r *Run) RunSnapshot {
	t.Helper()

	select {
	case <-r.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("run did not finish")
	}

	return r.Snapshot()
}

func TestRunnerInlineNestedResult(t *testing.T) {
	rn, rec := newTestRunner(t)
	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25"})
	s := wait(t, r)

	if s.State != RunDone || s.Source != "inline" || s.Grid == nil || s.Job == nil || s.StagesDone != s.Stages || s.Stages != 13 || s.JobDetails == nil {
		t.Fatalf("snapshot = %+v", s)
	}

	rows, lines, complete := s.Grid.Size()
	if rows != 25 || lines <= rows || !complete {
		t.Fatalf("grid = %d rows %d lines complete=%v", rows, lines, complete)
	}

	// Row 3 (order_id 4) has 3 items; its first item has tags tag0..tag(n).
	cols := s.Grid.Columns()
	if cols[3].Name != "customer.tier" || cols[4].Name != "items.sku" || cols[7].Name != "items.tags" {
		t.Fatalf("columns = %+v", cols)
	}

	first, _ := s.Grid.FirstLine(3)
	c, p, err := s.Grid.Cell(first, 0)

	if err != nil || c.V != int64(4) || p.Lines < 3 {
		t.Fatalf("row 3 = %+v %+v %v", c, p, err)
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()

	if rec.states[0] != RunRunning || rec.states[len(rec.states)-1] != RunDone {
		t.Errorf("state sequence = %v", rec.states)
	}
}

func TestRunnerPagesOverRESTWithoutStorage(t *testing.T) {
	rn, _ := newTestRunner(t)
	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25000"})
	s := wait(t, r)

	if s.State != RunDone || s.Source != "rest" || s.TotalRows != 25000 {
		t.Fatalf("snapshot = %+v", s)
	}

	// Only the first window loads; the rest comes on demand.
	if rows := fetchAll(t, r); rows != 25000 {
		t.Fatalf("rows = %d", rows)
	}
}

// fetchAll checks the first window stopped short, then asks for more until
// the run has no more rows; it returns the final row count.
func fetchAll(t *testing.T, r *Run) int64 {
	t.Helper()

	waitFor(t, func() bool { s := r.Snapshot(); return s.More && !s.LoadingMore })

	first, _, _ := r.Snapshot().Grid.Size()
	if first < DefaultFetchWindow || first >= r.Snapshot().TotalRows {
		t.Fatalf("first window = %d rows of %d", first, r.Snapshot().TotalRows)
	}

	for r.Snapshot().More {
		r.FetchMore(DefaultFetchWindow)
		waitFor(t, func() bool { s := r.Snapshot(); return !s.LoadingMore || !s.More })
		waitFor(t, func() bool {
			s := r.Snapshot()
			n, _, _ := s.Grid.Size()

			return !s.More || n > first && !s.LoadingMore
		})

		first, _, _ = r.Snapshot().Grid.Size()
	}

	if err := r.Snapshot().FetchErr; err != nil {
		t.Fatal(err)
	}

	rows, _, _ := r.Snapshot().Grid.Size()

	return rows
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out; snapshot %+v", "")
		}

		time.Sleep(2 * time.Millisecond)
	}
}

func TestRunnerErrorsCancelAndDDL(t *testing.T) {
	rn, _ := newTestRunner(t)

	s := wait(t, rn.Start(bq.QueryRequest{SQL: "SELEC broken"}))
	if s.State != RunFailed || !errors.Is(s.Err, bq.ErrQueryFailed) {
		t.Errorf("syntax error run = %+v", s)
	}

	r := rn.Start(bq.QueryRequest{SQL: "SELECT 1"})
	time.Sleep(50 * time.Millisecond)
	r.Cancel()

	if cs := wait(t, r); cs.State != RunCancelled {
		t.Errorf("cancelled run = %v (%v)", cs.State, cs.Err)
	}

	s = wait(t, rn.Start(bq.QueryRequest{SQL: "CREATE TABLE d.t (x INT64)"}))
	if s.State != RunDone || s.Grid != nil || s.Result.Statement != "CREATE_TABLE" || s.Summary == nil {
		t.Errorf("DDL run = %+v", s)
	}
}

// fakeStorage serves the fake orders rows as JSON blobs (instead of IPC) to
// exercise the spill path without a gRPC server.
type fakeStorage struct {
	rows    int
	perBlob int
}

func (f fakeStorage) RawBatches(ctx context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(yield func(bqstorage.RawBatch, error) bool) {
		for start := 0; start < f.rows; start += f.perBlob {
			n := min(f.perBlob, f.rows-start)

			data, err := json.Marshal(fakeOrderRows(start, n))
			if err != nil || ctx.Err() != nil {
				yield(bqstorage.RawBatch{}, errors.Join(err, ctx.Err()))

				return
			}

			if !yield(bqstorage.RawBatch{Rows: int64(n), Data: data}, nil) {
				return
			}
		}
	}
}

// DecodeRecord returns the blob's orders as the Arrow record the Storage
// path would read, built from the first order id and the row count.
func (f fakeStorage) DecodeRecord(raw []byte) (arrow.RecordBatch, error) {
	var rows []*bigquery.TableRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}

	start := 0

	if len(rows) > 0 {
		id, ok := rows[0].F[0].V.(string)
		if !ok {
			return nil, errors.New("fake storage: order id is not a string")
		}

		n, err := strconv.Atoi(id)
		if err != nil {
			return nil, err
		}

		start = n - 1
	}

	return fakeOrdersBatch(FakeOrdersArrowSchema(), start, len(rows))
}

func (f fakeStorage) Schema() *arrow.Schema { return nil }
func (f fakeStorage) EstimatedRows() int64  { return int64(f.rows) }
func (f fakeStorage) EstimatedBytes() int64 { return int64(f.rows) * 100 }

func (f fakeStorage) DecodeRows(_ []results.Field, raw []byte) ([][]any, error) {
	var rows []*bigquery.TableRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}

	return bq.DecodeRows(FakeOrdersSchema().Fields, rows)
}

type destBackend struct{ FakeBackend }

// Query reports a destination table so the runner takes the storage path.
func (d *destBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	res, err := d.FakeBackend.Query(ctx, req)
	if res != nil {
		res.Destination = &bq.TableRef{Project: FakeProject, Dataset: "_anon", Table: "anon1"}
	}

	return res, err
}

func TestRunnerStreamsLargeResultsThroughSpill(t *testing.T) {
	opener := func(context.Context, bq.TableRef) (StorageSession, error) {
		return fakeStorage{rows: 50_000, perBlob: 4096}, nil
	}

	rec := &recorder{}
	rn := NewRunner(RunnerOptions{
		Backend: &destBackend{}, Metadata: &FakeBackend{}, Storage: opener,
		Post: func(fn func()) { fn() }, OnUpdate: rec.onUpdate, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 50000"})
	s := wait(t, r)

	if s.State != RunDone || s.Source != "storage" {
		t.Fatalf("snapshot = %+v", s)
	}

	if rows := fetchAll(t, r); rows != 50_000 {
		t.Fatalf("rows after paging = %d", rows)
	}

	s = r.Snapshot()

	rows, lines, _ := s.Grid.Size()
	if rows != 50_000 || lines < rows {
		t.Fatalf("grid = %d rows %d lines", rows, lines)
	}

	// Random access deep into the spill file.
	if c, p, err := s.Grid.Cell(lines-1, 0); err != nil || p.Row != rows-1 || (c.Kind != results.Value && c.Kind != results.Blank) {
		t.Fatalf("last line = %+v %+v %v", c, p, err)
	}

	r.Close()

	rec.mu.Lock()
	updates := rec.updates
	rec.mu.Unlock()

	if updates > 200 {
		t.Errorf("UI updates not throttled: %d", updates)
	}
}

func TestRunnerPreviewFallsBackToQueryWithoutStorage(t *testing.T) {
	rn, _ := newTestRunner(t)
	s := wait(t, rn.Preview(bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "events"}))

	if s.State != RunDone || s.Kind != "preview" || s.Grid == nil {
		t.Fatalf("preview = %+v", s)
	}

	if rows, _, _ := s.Grid.Size(); rows != results.DefaultPreviewRows {
		t.Errorf("preview rows = %d", rows)
	}
}

func TestPreviewQueryTimesOutAndCancels(t *testing.T) {
	be := &FakeBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	ref := bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "orders_view"}

	// The fake takes fakeRunTime to run; a shorter cap must time out.
	s := wait(t, rn.PreviewQuery(ref, bq.QueryRequest{Project: FakeProject}, 20*time.Millisecond))
	if s.State != RunFailed || !errors.Is(s.Err, ErrPreviewTimeout) {
		t.Fatalf("timed-out preview = %v %v", s.State, s.Err)
	}

	if p := Explain(s.Err); !p.Warning || !strings.Contains(p.Title, "10 seconds") {
		t.Errorf("explained = %+v", p)
	}

	s = wait(t, rn.PreviewQuery(ref, bq.QueryRequest{Project: FakeProject}, PreviewQueryTimeout))
	if s.State != RunDone || s.Grid == nil {
		t.Fatalf("preview = %v %v", s.State, s.Err)
	}

	if rows, _, _ := s.Grid.Size(); rows == 0 || rows > results.DefaultPreviewRows {
		t.Errorf("preview rows = %d", rows)
	}
}

type arrowStorage struct {
	mem     memory.Allocator
	schema  *arrow.Schema
	batches [][]byte
	rows    int64
	decodes atomic.Int64 // DecodeRows calls
}

func (a *arrowStorage) RawBatches(ctx context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(yield func(bqstorage.RawBatch, error) bool) {
		for _, b := range a.batches {
			if ctx.Err() != nil {
				yield(bqstorage.RawBatch{}, ctx.Err())

				return
			}

			if !yield(bqstorage.RawBatch{Rows: a.rows, Data: b}, nil) {
				return
			}
		}
	}
}

func (a *arrowStorage) DecodeRecord(raw []byte) (arrow.RecordBatch, error) {
	rdr, err := ipc.NewReader(bytes.NewReader(raw), ipc.WithAllocator(a.mem))
	if err != nil {
		return nil, err
	}
	defer rdr.Release()

	if !rdr.Next() {
		if err := rdr.Err(); err != nil {
			return nil, err
		}

		return nil, errors.New("empty arrow ipc stream")
	}

	rec := rdr.RecordBatch()
	rec.Retain()

	return rec, nil
}

func (a *arrowStorage) LineCounts(fields []results.Field, raw []byte) ([]int, error) {
	rec, err := a.DecodeRecord(raw)
	if err != nil {
		return nil, err
	}
	defer rec.Release()

	return results.RecordLines(fields, rec)
}

func (a *arrowStorage) DecodeRows(fields []results.Field, raw []byte) ([][]any, error) {
	a.decodes.Add(1)

	rec, err := a.DecodeRecord(raw)
	if err != nil {
		return nil, err
	}
	defer rec.Release()

	return results.RowsFromRecord(fields, rec)
}

func (a *arrowStorage) Schema() *arrow.Schema { return a.schema }
func (a *arrowStorage) EstimatedRows() int64  { return a.rows }
func (a *arrowStorage) EstimatedBytes() int64 { return a.rows * 128 }

type arrowNestedBackend struct {
	FakeBackend
	schema *bigquery.TableSchema
}

func (b *arrowNestedBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	res, err := b.FakeBackend.Query(ctx, req)
	if err != nil {
		return nil, err
	}

	res.Schema = b.schema
	res.RawRows = nil
	res.TotalRows = 3
	res.Destination = &bq.TableRef{Project: FakeProject, Dataset: "_anon", Table: "nested_arrow"}

	return res, nil
}

func TestRunnerArrowStorageNestedPipeline(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	tagList := arrow.ListOf(arrow.BinaryTypes.String)
	itemType := arrow.StructOf(
		arrow.Field{Name: "sku", Type: arrow.BinaryTypes.String, Nullable: true},
		arrow.Field{Name: "price", Type: &arrow.Decimal128Type{Precision: 38, Scale: 2}, Nullable: true},
		arrow.Field{Name: "tags", Type: tagList},
	)
	arrowSchema := arrow.NewSchema([]arrow.Field{
		{Name: "id", Type: arrow.PrimitiveTypes.Int64, Nullable: false},
		{Name: "meta", Type: arrow.StructOf(
			arrow.Field{Name: "owner", Type: arrow.BinaryTypes.String, Nullable: true},
			arrow.Field{Name: "t", Type: arrow.FixedWidthTypes.Time64us, Nullable: true},
		), Nullable: true},
		{Name: "items", Type: arrow.ListOf(itemType)},
	}, nil)

	bqSchema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER", Mode: "REQUIRED"},
		{Name: "meta", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{
			{Name: "owner", Type: "STRING"},
			{Name: "t", Type: "TIME"},
		}},
		{Name: "items", Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{
			{Name: "sku", Type: "STRING"},
			{Name: "price", Type: "NUMERIC"},
			{Name: "tags", Type: "STRING", Mode: "REPEATED"},
		}},
	}}

	b := array.NewRecordBuilder(mem, arrowSchema)
	defer b.Release()

	// Row 0: nested struct + 2 items (first item has 2 tags).
	b.Field(0).(*array.Int64Builder).Append(10)
	mb := b.Field(1).(*array.StructBuilder)
	mb.Append(true)
	mb.FieldBuilder(0).(*array.StringBuilder).Append("ana")
	mb.FieldBuilder(1).(*array.Time64Builder).Append(arrow.Time64((9*3600 + 15*60) * 1_000_000))

	ilb := b.Field(2).(*array.ListBuilder)
	ilb.Append(true)
	isb := ilb.ValueBuilder().(*array.StructBuilder)
	p1, _ := decimal128.FromString("19.95", 38, 2)
	isb.Append(true)
	isb.FieldBuilder(0).(*array.StringBuilder).Append("SKU-1")
	isb.FieldBuilder(1).(*array.Decimal128Builder).Append(p1)
	tlb := isb.FieldBuilder(2).(*array.ListBuilder)
	tlb.Append(true)
	tlb.ValueBuilder().(*array.StringBuilder).Append("blue")
	tlb.ValueBuilder().(*array.StringBuilder).Append("sale")

	p2, _ := decimal128.FromString("5.00", 38, 2)
	isb.Append(true)
	isb.FieldBuilder(0).(*array.StringBuilder).Append("SKU-2")
	isb.FieldBuilder(1).(*array.Decimal128Builder).Append(p2)
	tlb.Append(true)

	// Row 1: NULL struct + empty items list.
	b.Field(0).(*array.Int64Builder).Append(20)
	mb.AppendNull()
	ilb.Append(true)

	// Row 2: non-NULL struct with NULL field + 1 item.
	b.Field(0).(*array.Int64Builder).Append(30)
	mb.Append(true)
	mb.FieldBuilder(0).(*array.StringBuilder).AppendNull()
	mb.FieldBuilder(1).(*array.Time64Builder).Append(arrow.Time64(0))
	ilb.Append(true)
	isb.Append(true)
	isb.FieldBuilder(0).(*array.StringBuilder).Append("SKU-3")
	isb.FieldBuilder(1).(*array.Decimal128Builder).AppendNull()
	tlb.Append(true)
	tlb.ValueBuilder().(*array.StringBuilder).Append("new")

	rec := b.NewRecordBatch()
	defer rec.Release()

	var buf bytes.Buffer

	w := ipc.NewWriter(&buf, ipc.WithSchema(arrowSchema), ipc.WithAllocator(mem))
	if err := w.Write(rec); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	sess := &arrowStorage{mem: mem, schema: arrowSchema, batches: [][]byte{buf.Bytes()}, rows: 3}
	be := &arrowNestedBackend{schema: bqSchema}
	rn := NewRunner(RunnerOptions{
		Backend: be, Metadata: &FakeBackend{},
		Storage: func(context.Context, bq.TableRef) (StorageSession, error) { return sess, nil },
		Post:    func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT id, meta, items FROM nested"})
	defer r.Close()

	s := wait(t, r)
	if s.State != RunDone || s.Source != "storage" || s.Grid == nil {
		t.Fatalf("snapshot = %+v", s)
	}

	rows, lines, complete := s.Grid.Size()
	if rows != 3 || lines != 5 || !complete {
		t.Fatalf("grid = %d rows %d lines complete=%v", rows, lines, complete)
	}

	// Ingest counts lines from Arrow: no batch is decoded into rows until
	// the grid reads cells.
	if n := sess.decodes.Load(); n != 0 {
		t.Fatalf("streaming decoded %d batches into rows, want 0", n)
	}

	// Verify Grid.Cell across sub-rows and NULL struct expansion.
	cPrice, _, err := s.Grid.Cell(0, 4) // items.price
	if err != nil || cPrice.Kind != results.Value || cPrice.V != "19.95" {
		t.Fatalf("line 0 price = %+v, err=%v", cPrice, err)
	}

	cTag2, _, err := s.Grid.Cell(1, 5) // items.tags[1]
	if err != nil || cTag2.Kind != results.Value || cTag2.V != "sale" {
		t.Fatalf("line 1 tag = %+v, err=%v", cTag2, err)
	}

	cNullOwner, _, err := s.Grid.Cell(3, 1) // row 1 meta.owner (NULL struct)
	if err != nil || cNullOwner.Kind != results.Null {
		t.Fatalf("row 1 meta.owner = %+v, err=%v", cNullOwner, err)
	}

	// Verify AppendRowJSON matches decoded row 0 structure.
	row0, err := s.Grid.Row(0)
	if err != nil {
		t.Fatal(err)
	}

	gotJSON := string(results.AppendRowJSON(nil, s.Grid.Fields(), row0))
	wantJSON := `{"id":"10","meta":{"owner":"ana","t":"09:15:00"},"items":[{"sku":"SKU-1","price":"19.95","tags":["blue","sale"]},{"sku":"SKU-2","price":"5","tags":[]}]}`

	if gotJSON != wantJSON {
		t.Fatalf("AppendRowJSON:\n got: %s\nwant: %s", gotJSON, wantJSON)
	}

	if !reflect.DeepEqual(results.Leaves(s.Grid.Fields())[0].Name, "id") {
		t.Fatal("unexpected first leaf")
	}
}

func TestRunnerCloseWhilePaused(t *testing.T) {
	opener := func(context.Context, bq.TableRef) (StorageSession, error) {
		return fakeStorage{rows: 50_000, perBlob: 4096}, nil
	}

	rn := NewRunner(RunnerOptions{
		Backend: &destBackend{}, Metadata: &FakeBackend{}, Storage: opener,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 50000"})
	wait(t, r)
	waitFor(t, func() bool { return r.Snapshot().More })

	closed := make(chan struct{})

	go func() {
		r.Close()
		close(closed)
	}()

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hung on a paused fetcher")
	}

	// Asking for more after Close is harmless.
	r.FetchMore(DefaultFetchWindow)
}

// streamedFixture streams the storage fixture's batches.
type streamedFixture struct {
	fixtureSession

	raws [][]byte
}

func (f streamedFixture) RawBatches(context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(yield func(bqstorage.RawBatch, error) bool) {
		for _, raw := range f.raws {
			if !yield(bqstorage.RawBatch{Data: raw}, nil) {
				return
			}
		}
	}
}

// TestRunCloseReleasesGridCaches checks that closing a run returns its
// grid's share of the shared cache budgets at once, instead of after the
// grid is collected.
func TestRunCloseReleasesGridCaches(t *testing.T) {
	sc, sm, raws := storageFixture(t, 2, 1000)
	sess := streamedFixture{sc: sc, schemaMsg: sm, raws: raws}
	rn := NewRunner(RunnerOptions{
		Backend: &arrowNestedBackend{schema: FakeOrdersSchema()}, Metadata: &FakeBackend{},
		Storage: func(context.Context, bq.TableRef) (StorageSession, error) { return sess, nil },
		Post:    func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders"})

	s := wait(t, r)
	if s.State != RunDone || s.Source != "storage" || s.Grid == nil {
		t.Fatalf("snapshot = %v %q %v", s.State, s.Source, s.Err)
	}

	if _, _, err := s.Grid.Cell(0, 0); err != nil {
		t.Fatal(err)
	}

	if st := s.Grid.CacheStats(); st.ChunkEntries == 0 || st.RowEntries == 0 {
		t.Fatalf("nothing cached before Close: %+v", st)
	}

	r.Close()

	if st := s.Grid.CacheStats(); st != (results.CacheStats{}) {
		t.Fatalf("closed run's grid still caches %+v", st)
	}
}

// recordCountingSession counts the session's record decodes outside
// ingest (fixtureSession counts lines with its own decoder).
type recordCountingSession struct {
	fixtureSession

	records *int
}

func (s recordCountingSession) DecodeRecord(raw []byte) (arrow.RecordBatch, error) {
	*s.records++

	return s.fixtureSession.DecodeRecord(raw)
}

// TestStorageHugeBatchReadsOneRecord checks that a 100k-row batch is one
// record chunk: reading every row decodes the record once, and rows and
// lines equal a whole-batch row decode, across the old split edges too.
func TestStorageHugeBatchReadsOneRecord(t *testing.T) {
	const rows = 100_000

	sc, sm, raws := storageFixture(t, 1, rows)
	fields := storageFields()

	build := func(spill *results.SpillStore, err error) *results.Grid {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = spill.Close() })

		g := results.NewGrid(fields, spill)

		if err := results.AppendSpilled(g, spill, raws[0]); err != nil {
			t.Fatal(err)
		}

		g.Finish(nil)

		return g
	}

	var records int

	got := build(newStorageSpill(t.TempDir(), recordCountingSession{fixtureSession{sc: sc, schemaMsg: sm}, &records}, fields))
	want := build(results.NewSpillStore(t.TempDir(), decodeRawRows(sc, sm, fields)))

	nRows, lines, _ := want.Size()
	if r, l, _ := got.Size(); r != nRows || l != lines || r != rows {
		t.Fatalf("size %d/%d vs %d/%d whole", r, l, nRows, lines)
	}

	for row := range nRows {
		rw, _ := want.Row(row)
		if rg, err := got.Row(row); err != nil || !reflect.DeepEqual(rg, rw) {
			t.Fatalf("row %d differs (err %v)", row, err)
		}
	}

	if records != 1 || got.ChunkLoads() != 1 {
		t.Fatalf("full scan: %d record decodes, %d chunk loads; want 1 of each", records, got.ChunkLoads())
	}

	// Every cell of the lines around the old split edges (16,384 rows).
	for _, edge := range []int64{16_384, 32_768} {
		first, err := want.FirstLine(edge - 2)
		if err != nil {
			t.Fatal(err)
		}

		last, err := want.FirstLine(edge + 2)
		if err != nil {
			t.Fatal(err)
		}

		for line := first; line < last; line++ {
			cw, _, _ := want.LineCells(line, nil)
			if cg, _, err := got.LineCells(line, nil); err != nil || !reflect.DeepEqual(cg, cw) {
				t.Fatalf("line %d differs (err %v)", line, err)
			}
		}
	}
}

// cancelBackend reports each CancelJob on cancels. Its Query, when set,
// replaces the fake's.
type cancelBackend struct {
	*FakeBackend
	query   func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error)
	cancels chan bq.JobRef
}

func (b *cancelBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if b.query != nil {
		return b.query(ctx, req)
	}

	return b.FakeBackend.Query(ctx, req)
}

func (b *cancelBackend) CancelJob(_ context.Context, job bq.JobRef) error {
	b.cancels <- job

	return nil
}

// TestRunCancelSendsJobCancelOnce checks that Stop cancels the BigQuery job
// exactly once, also when BigQuery names the job only after Stop.
func TestRunCancelSendsJobCancelOnce(t *testing.T) {
	ref := bq.JobRef{Project: "proj", Location: "US", JobID: "job_42"}

	start := func(t *testing.T, query func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error)) (*Run, *cancelBackend) {
		t.Helper()

		be := &cancelBackend{FakeBackend: &FakeBackend{}, query: query, cancels: make(chan bq.JobRef, 4)}
		rn := NewRunner(RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

		return rn.Start(bq.QueryRequest{Project: "proj", SQL: "SELECT 1"}), be
	}

	wantOne := func(t *testing.T, be *cancelBackend) {
		t.Helper()

		select {
		case got := <-be.cancels:
			if got != ref {
				t.Fatalf("CancelJob(%+v), want %+v", got, ref)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("CancelJob was not sent")
		}
	}

	wantNone := func(t *testing.T, be *cancelBackend) {
		t.Helper()

		// The cancel goes out on a goroutine: give a wrong one time to arrive.
		select {
		case got := <-be.cancels:
			t.Fatalf("CancelJob(%+v) sent unasked", got)
		case <-time.After(100 * time.Millisecond):
		}
	}

	t.Run("job named after Cancel", func(t *testing.T) {
		inQuery, named := make(chan struct{}), make(chan struct{})
		run, be := start(t, func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
			close(inQuery)
			<-named
			req.OnJob(ref)

			return nil, ctx.Err()
		})

		<-inQuery
		run.Cancel()
		close(named)
		<-run.Done()
		wantOne(t, be)
		run.Close()
		wantNone(t, be)
	})

	t.Run("job named before Cancel", func(t *testing.T) {
		named := make(chan struct{})
		run, be := start(t, func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
			req.OnJob(ref)
			close(named)
			<-ctx.Done()

			return nil, ctx.Err()
		})

		<-named
		run.Cancel()
		wantOne(t, be)
		run.Close()
		wantNone(t, be)
	})

	t.Run("finished run", func(t *testing.T) {
		run, be := start(t, nil)
		<-run.Done()

		if s := run.Snapshot(); s.State != RunDone {
			t.Fatalf("state %v, err %v", s.State, s.Err)
		}

		run.Close()
		wantNone(t, be)
	})

	// After Stop, bq.Client.Query returns at once and reports the job
	// BigQuery names later, after the run ended and even after Close.
	t.Run("job named after the run ended", func(t *testing.T) {
		inQuery := make(chan struct{})

		var late func(bq.JobRef)

		run, be := start(t, func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
			late = req.OnJob
			close(inQuery)
			<-ctx.Done()

			return nil, ctx.Err()
		})

		<-inQuery
		run.Cancel()
		<-run.Done()
		run.Close()
		wantNone(t, be)

		late(ref)
		wantOne(t, be)

		if job := run.Snapshot().Job; job == nil || *job != ref {
			t.Errorf("the ended run's job is %+v, want the late %+v", job, ref)
		}

		late(ref)
		wantNone(t, be)
	})

	t.Run("never stopped, job named after the run ended", func(t *testing.T) {
		var late func(bq.JobRef)

		run, be := start(t, func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
			late = req.OnJob

			return (&FakeBackend{}).Query(ctx, req)
		})

		<-run.Done()

		if s := run.Snapshot(); s.State != RunDone {
			t.Fatalf("state %v, err %v", s.State, s.Err)
		}

		run.Close()
		late(ref)
		wantNone(t, be)
	})
}

// TestLateJobUpdatesHistory stops a run before BigQuery names its job:
// the history entry recorded when the run ended gets the job's ID once
// BigQuery names it, and stays the only entry.
func TestLateJobUpdatesHistory(t *testing.T) {
	w, _, db := picksWorkspace(t)
	ctx := context.Background()
	ref := bq.JobRef{Project: "proj", Location: "US", JobID: "job_late"}
	inQuery := make(chan struct{})

	var late func(bq.JobRef)

	be := &cancelBackend{FakeBackend: &FakeBackend{}, cancels: make(chan bq.JobRef, 4)}
	be.query = func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
		late = req.OnJob
		close(inQuery)
		<-ctx.Done()

		return nil, ctx.Err()
	}

	rn := NewRunner(RunnerOptions{
		Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		OnLateJob: w.LateJob,
	})

	run := rn.Start(bq.QueryRequest{Project: "proj", SQL: "SELECT stopped"})
	<-inQuery
	run.Cancel()
	w.Finished(wait(t, run), "billing", w.FileID())
	run.Close()

	late(ref)
	w.FinishRuns(5 * time.Second)

	runs, err := db.FileRuns(ctx, w.FileID(), "", 10)
	if err != nil || len(runs) != 1 || runs[0].JobID != "job_late" || runs[0].State != "cancelled" {
		t.Fatalf("history = %+v, %v; want one cancelled run with job_late", runs, err)
	}
}

// TestLateJobFindsItsOwnEntry records two runs with the same start and SQL
// (two windows, the same millisecond): each late job lands on its own
// run's entry, never on the other's, even when only one run gets one.
func TestLateJobFindsItsOwnEntry(t *testing.T) {
	ctx := context.Background()
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	job := func(id string) *bq.JobRef { return &bq.JobRef{Project: "proj", Location: "US", JobID: id} }

	snap := func(id int, state RunState) RunSnapshot {
		return RunSnapshot{ID: id, Kind: RunKindQuery, Started: started, SQL: "SELECT 1", State: state}
	}

	jobs := func(t *testing.T, w *Workspace, db *store.DB) map[RunState]string {
		t.Helper()
		w.FinishRuns(5 * time.Second)

		runs, err := db.SearchRuns(ctx, "", 10)
		if err != nil || len(runs) != 2 {
			t.Fatalf("history %+v, %v; want 2 entries", runs, err)
		}

		out := map[RunState]string{}
		for _, r := range runs {
			for _, s := range []RunState{RunCancelled, RunFailed} {
				if r.State == s.String() {
					out[s] = r.JobID
				}
			}
		}

		return out
	}

	t.Run("both late, in run order", func(t *testing.T) {
		w, _, db := picksWorkspace(t)
		a, b := snap(1, RunCancelled), snap(2, RunFailed)
		w.Finished(a, "billing", w.FileID())
		w.Finished(b, "billing", w.FileID())

		a.Job, b.Job = job("job_of_A"), job("job_of_B")
		w.LateJob(a)
		w.LateJob(b)

		if got := jobs(t, w, db); got[RunCancelled] != "job_of_A" || got[RunFailed] != "job_of_B" {
			t.Fatalf("jobs by entry %v", got)
		}
	})

	t.Run("only the older run late", func(t *testing.T) {
		w, _, db := picksWorkspace(t)
		a, b := snap(1, RunCancelled), snap(2, RunFailed)
		w.Finished(a, "billing", w.FileID())
		w.Finished(b, "billing", w.FileID())

		a.Job = job("job_of_A")
		w.LateJob(a)

		if got := jobs(t, w, db); got[RunCancelled] != "job_of_A" || got[RunFailed] != "" {
			t.Fatalf("jobs by entry %v", got)
		}
	})
}
