package app

import (
	"bytes"
	"context"
	"io"
	"iter"
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
)

// Benchmarks of the result pipeline: REST decoding, grid viewports, copy,
// JSON lines and the Storage Read API spill path. Run them pinned to one
// core, e.g.
//
//	taskset -c 4 go test ./internal/app -run '^$' -bench . -benchmem -count 6
//
// The retained-heap benchmarks report B/row, B/chunk and objects/row; run
// them with -benchtime=1x.

const (
	benchRows      = 200_000
	benchBatchRows = 10_000
)

// benchSink keeps benchmark results observable.
var benchSink int

func restGrid(tb testing.TB, n int) *results.Grid {
	tb.Helper()

	schema := FakeOrdersSchema()
	fields := results.FieldsFromREST(schema.Fields)
	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)

	for start := 0; start < n; start += restPageRows {
		rows, err := bq.DecodeRows(schema.Fields, fakeOrderRows(start, min(restPageRows, n-start)))
		if err != nil {
			tb.Fatal(err)
		}

		results.AppendRows(g, m, rows)
	}

	return g
}

// heapDelta measures the live heap retained by build's result.
func heapDelta(build func() any) (bytes, objects float64, keep any) {
	var m0, m1 runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&m0)

	keep = build()

	runtime.GC()
	runtime.ReadMemStats(&m1)

	return float64(m1.HeapAlloc) - float64(m0.HeapAlloc), float64(m1.HeapObjects) - float64(m0.HeapObjects), keep
}

// BenchmarkDecodeRESTPage decodes one 10k-row getQueryResults page (JSON
// already parsed).
func BenchmarkDecodeRESTPage(b *testing.B) {
	schema := FakeOrdersSchema()
	page := fakeOrderRows(0, restPageRows)

	b.ReportAllocs()

	for b.Loop() {
		if _, err := bq.DecodeRows(schema.Fields, page); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRetainedHeapREST reports the heap a REST (MemoryStore) grid of
// 200k rows retains.
func BenchmarkRetainedHeapREST(b *testing.B) {
	var bytes, objects float64

	for b.Loop() {
		var keep any

		bytes, objects, keep = heapDelta(func() any { return restGrid(b, benchRows) })
		runtime.KeepAlive(keep)
	}

	b.ReportMetric(bytes/benchRows, "B/row")
	b.ReportMetric(objects/benchRows, "objects/row")
}

// viewport mimics one NSTableView pass over visible lines: per line the
// row view (RowSeparator → Locate), the gutter (Locate) and every column
// (Cell + FormatCell), as gridSource does.
func viewport(g *results.Grid, cols []results.Column, first int64, n int) int {
	total := 0

	for line := first; line < first+int64(n); line++ {
		if pos, err := g.Locate(line); err == nil && pos.Last() {
			total++
		}

		if pos, err := g.Locate(line); err == nil && pos.First() {
			total += len(Count(uint64(pos.Row + 1)))
		}

		for i, c := range cols {
			id := "c" + strconv.Itoa(i) // objc identifier → Go string, then parsed

			j, err := strconv.Atoi(id[1:])
			if err != nil {
				continue
			}

			cell, _, err := g.Cell(line, j)
			if err != nil {
				continue
			}

			if cell.Kind == results.Value {
				total += len(results.FormatCell(c.Type, cell.V))
			}
		}
	}

	return total
}

func BenchmarkGridViewportRandom(b *testing.B) {
	g := restGrid(b, benchRows)
	_, lines, _ := g.Size()
	cols := g.Columns()
	rng := rand.New(rand.NewPCG(1, 2))

	b.ReportAllocs()

	for b.Loop() {
		benchSink += viewport(g, cols, rng.Int64N(lines-40), 40)
	}
}

func BenchmarkGridViewportSequential(b *testing.B) {
	g := restGrid(b, benchRows)
	_, lines, _ := g.Size()
	cols := g.Columns()

	var first int64

	b.ReportAllocs()

	for b.Loop() {
		benchSink += viewport(g, cols, first, 40)
		first = (first + 37) % (lines - 40)
	}
}

// BenchmarkColumnsSample is ResultsPane.columns() minus the AppKit
// measuring: 200 lines per column, column-major.
func BenchmarkColumnsSample(b *testing.B) {
	g := restGrid(b, 20_000)
	cols := g.Columns()

	b.ReportAllocs()

	for b.Loop() {
		n := 0

		for i, c := range cols {
			for line := range int64(200) {
				if cell, _, err := g.Cell(line, i); err == nil && cell.Kind == results.Value {
					n += len(results.FormatCell(c.Type, cell.V))
				}
			}
		}

		_ = n
	}
}

// BenchmarkCopyLines is ResultsPane.copyLines for 20,001 lines.
func BenchmarkCopyLines(b *testing.B) {
	g := restGrid(b, benchRows)
	cols := g.Columns()

	b.ReportAllocs()

	for b.Loop() {
		var sb strings.Builder

		for line := range int64(20_001) {
			for i, c := range cols {
				if i > 0 {
					sb.WriteByte('\t')
				}

				if cell, _, err := g.Cell(line, i); err == nil && cell.Kind == results.Value {
					sb.WriteString(results.FormatCell(c.Type, cell.V))
				}
			}

			sb.WriteByte('\n')
		}
	}
}

// BenchmarkCopyLinesLineCells is BenchmarkCopyLines through Grid.LineCells,
// one call per line instead of one Cell call per column.
func BenchmarkCopyLinesLineCells(b *testing.B) {
	g := restGrid(b, benchRows)
	cols := g.Columns()

	var cells []results.Cell

	b.ReportAllocs()

	for b.Loop() {
		var sb strings.Builder

		for line := range int64(20_001) {
			cells, _, _ = g.LineCells(line, cells)

			for i, cell := range cells {
				if i > 0 {
					sb.WriteByte('\t')
				}

				if cell.Kind == results.Value {
					sb.WriteString(results.FormatCell(cols[i].Type, cell.V))
				}
			}

			sb.WriteByte('\n')
		}
	}
}

// BenchmarkJSONLine renders one JSON-pane cell (row JSON + syntax spans).
func BenchmarkJSONLine(b *testing.B) {
	g := restGrid(b, 20_000)
	fields := g.Fields()

	var i int64

	b.ReportAllocs()

	for b.Loop() {
		row, err := g.Row(i % 20_000)
		if err != nil {
			b.Fatal(err)
		}

		text := results.AppendRowJSON(nil, fields, row)
		_ = results.JSONSpans(string(text))
		i++
	}
}

// --- Storage Read API path: LZ4 Arrow IPC batches, as BigQuery sends them.

func ordersArrowSchema() *arrow.Schema {
	item := arrow.StructOf(
		arrow.Field{Name: "sku", Type: arrow.BinaryTypes.String, Nullable: true},
		arrow.Field{Name: "qty", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		arrow.Field{Name: "price", Type: &arrow.Decimal128Type{Precision: 38, Scale: 9}, Nullable: true},
		arrow.Field{Name: "tags", Type: arrow.ListOf(arrow.BinaryTypes.String)},
	)

	return arrow.NewSchema([]arrow.Field{
		{Name: "order_id", Type: arrow.PrimitiveTypes.Int64},
		{Name: "created_at", Type: &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}, Nullable: true},
		{Name: "customer", Type: arrow.StructOf(
			arrow.Field{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
			arrow.Field{Name: "tier", Type: arrow.BinaryTypes.String, Nullable: true},
		), Nullable: true},
		{Name: "items", Type: arrow.ListOf(item)},
		{Name: "total", Type: arrow.PrimitiveTypes.Float64, Nullable: true},
	}, nil)
}

func builder[T any](tb testing.TB, v any) T {
	tb.Helper()

	t, ok := v.(T)
	if !ok {
		tb.Fatalf("builder is %T", v)
	}

	return t
}

func ordersBatch(tb testing.TB, sc *arrow.Schema, start, n int) arrow.RecordBatch {
	tb.Helper()

	bld := array.NewRecordBuilder(memory.DefaultAllocator, sc)
	defer bld.Release()

	ids := builder[*array.Int64Builder](tb, bld.Field(0))
	ts := builder[*array.TimestampBuilder](tb, bld.Field(1))
	cust := builder[*array.StructBuilder](tb, bld.Field(2))
	name := builder[*array.StringBuilder](tb, cust.FieldBuilder(0))
	tier := builder[*array.StringBuilder](tb, cust.FieldBuilder(1))
	items := builder[*array.ListBuilder](tb, bld.Field(3))
	total := builder[*array.Float64Builder](tb, bld.Field(4))
	it := builder[*array.StructBuilder](tb, items.ValueBuilder())
	sku := builder[*array.StringBuilder](tb, it.FieldBuilder(0))
	qty := builder[*array.Int64Builder](tb, it.FieldBuilder(1))
	price := builder[*array.Decimal128Builder](tb, it.FieldBuilder(2))
	tags := builder[*array.ListBuilder](tb, it.FieldBuilder(3))
	tag := builder[*array.StringBuilder](tb, tags.ValueBuilder())

	for id := start; id < start+n; id++ {
		ids.Append(int64(id + 1))
		ts.Append(arrow.Timestamp(int64(1_704_067_200_000_000) + int64(id)*3_600_000_000))
		cust.Append(true)
		name.Append([]string{"Ana", "Bruno", "Carla", "Diego", "Elisa"}[id%5])

		if id%3 == 2 {
			tier.AppendNull()
		} else {
			tier.Append([]string{"gold", "silver"}[id%3])
		}

		items.Append(true)

		for k := range id % 4 {
			it.Append(true)
			sku.Append([]string{"A-1", "B-7", "C-3", "D-9"}[(id+k)%4])
			qty.Append(int64(k + 1))
			price.Append(decimal128.FromI64(int64((10+k)*1_000_000_000 + id%100*10_000_000)))
			tags.Append(true)

			for t := range (id + k) % 3 {
				tag.Append("tag" + strconv.Itoa(t))
			}
		}

		total.Append(float64(id%1000) * 1.25)
	}

	return bld.NewRecordBatch()
}

// storageFixture returns the schema message and the LZ4 batch messages.
func storageFixture(tb testing.TB, batches, rowsPer int) (sc *arrow.Schema, schemaMsg []byte, raws [][]byte) {
	tb.Helper()

	sc = ordersArrowSchema()

	var schemaBuf bytes.Buffer

	if err := ipc.NewWriter(&schemaBuf, ipc.WithSchema(sc)).Close(); err != nil {
		tb.Fatal(err)
	}

	schemaOnly := schemaBuf.Bytes()
	raws = make([][]byte, 0, batches)

	for i := range batches {
		var b bytes.Buffer

		w := ipc.NewWriter(&b, ipc.WithSchema(sc), ipc.WithLZ4())
		rec := ordersBatch(tb, sc, i*rowsPer, rowsPer)

		if err := w.Write(rec); err != nil {
			tb.Fatal(err)
		}

		rec.Release()

		if err := w.Close(); err != nil {
			tb.Fatal(err)
		}

		// Drop the schema header and the end-of-stream marker.
		raw := b.Bytes()[len(schemaOnly)-8:]
		raws = append(raws, append([]byte(nil), raw[:len(raw)-8]...))
	}

	return sc, schemaOnly[:len(schemaOnly)-8], raws
}

func decodeRaw(sc *arrow.Schema, schemaMsg, raw []byte) (arrow.RecordBatch, error) {
	rdr, err := ipc.NewReader(io.MultiReader(bytes.NewReader(schemaMsg), bytes.NewReader(raw)),
		ipc.WithAllocator(memory.DefaultAllocator), ipc.WithSchema(sc))
	if err != nil {
		return nil, err
	}
	defer rdr.Release()

	if !rdr.Next() {
		return nil, rdr.Err()
	}

	rec := rdr.RecordBatch()
	rec.Retain()

	return rec, nil
}

func storageFields() []results.Field {
	return results.FieldsFromREST(FakeOrdersSchema().Fields)
}

func decodeRawRows(sc *arrow.Schema, schemaMsg []byte, fields []results.Field) results.DecodeFunc {
	return func(raw []byte) ([][]any, error) {
		rec, err := decodeRaw(sc, schemaMsg, raw)
		if err != nil {
			return nil, err
		}
		defer rec.Release()

		return results.RowsFromRecord(fields, rec)
	}
}

// spillGrid builds a grid of the given batches over the app's Storage
// spill store (newStorageSpill); grid chunks are storage batches.
func spillGrid(tb testing.TB, batches int) (*results.Grid, *results.SpillStore) {
	tb.Helper()

	sc, sm, raws := storageFixture(tb, batches, benchBatchRows)
	fields := storageFields()

	spill, err := newStorageSpill(tb.TempDir(), fixtureSession{sc: sc, schemaMsg: sm}, fields)
	if err != nil {
		tb.Fatal(err)
	}

	tb.Cleanup(func() { _ = spill.Close() })

	g := results.NewGrid(fields, spill)

	for _, r := range raws {
		if err := results.AppendSpilled(g, spill, r); err != nil {
			tb.Fatal(err)
		}
	}

	g.Finish(nil)

	return g, spill
}

func TestStorageFixtureDecodes(t *testing.T) {
	sc, sm, raws := storageFixture(t, 2, 1000)

	rows, err := decodeRawRows(sc, sm, storageFields())(raws[1])
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 1000 {
		t.Fatalf("rows = %d", len(rows))
	}

	if rows[0][0] != int64(1001) {
		t.Fatalf("first order_id = %v", rows[0][0])
	}
}

// BenchmarkStorageDecodeChunk is what SpillStore.Load pays per chunk: IPC
// read + LZ4 + RowsFromRecord for a 10k-row batch.
func BenchmarkStorageDecodeChunk(b *testing.B) {
	sc, sm, raws := storageFixture(b, 1, benchBatchRows)
	decode := decodeRawRows(sc, sm, storageFields())

	b.ReportAllocs()

	for b.Loop() {
		if _, err := decode(raws[0]); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStorageDecodeOnly is IPC read + LZ4 without materializing rows.
func BenchmarkStorageDecodeOnly(b *testing.B) {
	sc, sm, raws := storageFixture(b, 1, benchBatchRows)

	b.ReportAllocs()

	for b.Loop() {
		rec, err := decodeRaw(sc, sm, raws[0])
		if err != nil {
			b.Fatal(err)
		}

		rec.Release()
	}
}

// BenchmarkStorageAppend is the ingest cost of one 10k-row batch
// (AppendSpilled: spill write + line counting).
func BenchmarkStorageAppend(b *testing.B) {
	sc, sm, raws := storageFixture(b, 1, benchBatchRows)
	fields := storageFields()

	spill, err := results.NewSpillStore(b.TempDir(), decodeRawRows(sc, sm, fields))
	if err != nil {
		b.Fatal(err)
	}
	defer spill.Close()

	g := results.NewGrid(fields, spill)

	b.ReportAllocs()

	for b.Loop() {
		if err := results.AppendSpilled(g, spill, raws[0]); err != nil {
			b.Fatal(err)
		}
	}
}

// fixtureSession serves the storage fixture as a StorageSession with the
// line counter the real session has.
type fixtureSession struct {
	sc        *arrow.Schema
	schemaMsg []byte
}

func (f fixtureSession) RawBatches(context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(func(bqstorage.RawBatch, error) bool) {}
}

func (f fixtureSession) DecodeRecord(raw []byte) (arrow.RecordBatch, error) {
	return decodeRaw(f.sc, f.schemaMsg, raw)
}

func (f fixtureSession) DecodeRows(fields []results.Field, raw []byte) ([][]any, error) {
	return decodeRawRows(f.sc, f.schemaMsg, fields)(raw)
}

func (f fixtureSession) LineCounts(fields []results.Field, raw []byte) ([]int, error) {
	rec, err := f.DecodeRecord(raw)
	if err != nil {
		return nil, err
	}
	defer rec.Release()

	return results.RecordLines(fields, rec)
}

func (f fixtureSession) Schema() *arrow.Schema { return f.sc }
func (f fixtureSession) EstimatedRows() int64  { return 0 }
func (f fixtureSession) EstimatedBytes() int64 { return 0 }

// BenchmarkStorageAppendLines is BenchmarkStorageAppend through the app's
// spill store, which counts lines from Arrow without decoding rows.
func BenchmarkStorageAppendLines(b *testing.B) {
	sc, sm, raws := storageFixture(b, 1, benchBatchRows)
	fields := storageFields()

	spill, err := newStorageSpill(b.TempDir(), fixtureSession{sc: sc, schemaMsg: sm}, fields)
	if err != nil {
		b.Fatal(err)
	}
	defer spill.Close()

	g := results.NewGrid(fields, spill)

	b.ReportAllocs()

	for b.Loop() {
		if err := results.AppendSpilled(g, spill, raws[0]); err != nil {
			b.Fatal(err)
		}
	}
}

func benchStorageViewport(b *testing.B, batches int) {
	b.Helper()

	g, _ := spillGrid(b, batches)
	_, lines, _ := g.Size()
	cols := g.Columns()
	rng := rand.New(rand.NewPCG(1, 2))
	loads := g.ChunkLoads()

	b.ReportAllocs()

	for b.Loop() {
		benchSink += viewport(g, cols, rng.Int64N(lines-40), 40)
	}

	b.ReportMetric(float64(g.ChunkLoads()-loads)/float64(b.N), "loads/op")

	st := g.CacheStats()
	b.ReportMetric(float64(st.ChunkBytes+st.RowBytes)/(1<<20), "cache-MiB")
}

// BenchmarkStorageViewport scrolls randomly over 20 x 10k-row batches
// (fits the chunk cache).
func BenchmarkStorageViewport(b *testing.B) { benchStorageViewport(b, 20) }

// BenchmarkStorageViewportMiss scrolls randomly over 48 x 10k-row batches,
// more than the chunk cache holds.
func BenchmarkStorageViewportMiss(b *testing.B) { benchStorageViewport(b, 48) }

// BenchmarkStorageColdViewport draws one 48-line viewport on an uncached
// 10k-row batch per op: a random jump into a batch the chunk cache does
// not hold. Each op reads through a fresh grid over the same spill store
// (building it is not timed).
func BenchmarkStorageColdViewport(b *testing.B) {
	g0, spill := spillGrid(b, 1)
	fields, cols := g0.Fields(), g0.Columns()
	_, lines, _ := g0.Size()

	counts := make([]int, benchBatchRows)
	for row := range int64(benchBatchRows) {
		first, err := g0.FirstLine(row)
		if err != nil {
			b.Fatal(err)
		}

		next := lines
		if row+1 < benchBatchRows {
			next, _ = g0.FirstLine(row + 1)
		}

		counts[row] = int(next - first)
	}

	g0.Release()

	rng := rand.New(rand.NewPCG(5, 6))

	var loads int64

	b.ReportAllocs()

	for b.Loop() {
		b.StopTimer()
		g := results.NewGrid(fields, spill)
		g.AddChunk(counts)
		g.Finish(nil)
		first := rng.Int64N(lines - 48)
		b.StartTimer()

		benchSink += viewport(g, cols, first, 48)

		b.StopTimer()
		loads += g.ChunkLoads()
		g.Release()
		b.StartTimer()
	}

	b.ReportMetric(float64(loads)/float64(b.N), "loads/op")
}

// BenchmarkStorageCopyLines copies the first 20,001 lines of 3 batches
// through LineCells per op, as ResultsPane.copyLines does; the chunks stay
// cached, so after the first op it reads warm chunks.
func BenchmarkStorageCopyLines(b *testing.B) {
	g, _ := spillGrid(b, 3)
	cols := g.Columns()

	var cells []results.Cell

	b.ReportAllocs()

	for b.Loop() {
		var sb strings.Builder

		for line := range int64(20_001) {
			cells, _, _ = g.LineCells(line, cells)

			for i, cell := range cells {
				if i > 0 {
					sb.WriteByte('\t')
				}

				if cell.Kind == results.Value {
					sb.WriteString(results.FormatCell(cols[i].Type, cell.V))
				}
			}

			sb.WriteByte('\n')
		}

		benchSink += sb.Len()
	}

	st := g.CacheStats()
	b.ReportMetric(float64(st.ChunkBytes)/(1<<20), "chunk-MiB")
}

// BenchmarkRetainedDecodedChunk reports the heap one decoded 10k-row chunk
// retains.
func BenchmarkRetainedDecodedChunk(b *testing.B) {
	sc, sm, raws := storageFixture(b, 1, benchBatchRows)
	decode := decodeRawRows(sc, sm, storageFields())

	var bytes, objects float64

	for b.Loop() {
		var keep any

		bytes, objects, keep = heapDelta(func() any {
			rows, err := decode(raws[0])
			if err != nil {
				b.Fatal(err)
			}

			return rows
		})
		runtime.KeepAlive(keep)
	}

	b.ReportMetric(bytes, "B/chunk")
	b.ReportMetric(bytes/benchBatchRows, "B/row")
	b.ReportMetric(objects/benchBatchRows, "objects/row")
}

const hugeBatchRows = 100_000

// hugeBatch is one 100k-row Storage batch with its session.
type hugeBatch struct {
	sess   fixtureSession
	raw    []byte
	fields []results.Field
}

func newHugeBatch(b *testing.B) hugeBatch {
	b.Helper()

	sc, sm, raws := storageFixture(b, 1, hugeBatchRows)

	return hugeBatch{sess: fixtureSession{sc: sc, schemaMsg: sm}, raw: raws[0], fields: storageFields()}
}

// grid spills and counts the batch as the app does; close removes the
// spill file.
func (h hugeBatch) grid(b *testing.B) (g *results.Grid, closeFn func()) {
	b.Helper()

	spill, err := newStorageSpill(b.TempDir(), h.sess, h.fields)
	if err != nil {
		b.Fatal(err)
	}

	g = results.NewGrid(h.fields, spill)

	if err := results.AppendSpilled(g, spill, h.raw); err != nil {
		b.Fatal(err)
	}

	g.Finish(nil)

	return g, func() { _ = spill.Close() }
}

// BenchmarkStorageHugeBatchMiss reads one random cell of a 100k-row batch
// per op with caching off, so every op is a chunk miss: the worst case of
// a viewport that crosses into an uncached part of a huge batch.
func BenchmarkStorageHugeBatchMiss(b *testing.B) {
	g, closeFn := newHugeBatch(b).grid(b)
	defer closeFn()

	g.Release() // no caching: every read loads its chunk

	_, lines, _ := g.Size()
	rng := rand.New(rand.NewPCG(3, 4))
	loads := g.ChunkLoads()

	b.ReportAllocs()

	for b.Loop() {
		if _, _, err := g.Cell(rng.Int64N(lines), 0); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportMetric(float64(g.ChunkLoads()-loads)/float64(b.N), "loads/op")
}

// BenchmarkStorageHugeBatchScan reads every row of a fresh 100k-row grid
// in order, as Select All then Copy does (exports of Storage results read
// Storage, not the grid). Building the grid is not timed.
func BenchmarkStorageHugeBatchScan(b *testing.B) {
	h := newHugeBatch(b)

	var loads int64

	b.ReportAllocs()

	for b.Loop() {
		b.StopTimer()
		g, closeFn := h.grid(b)
		b.StartTimer()

		for row := range int64(hugeBatchRows) {
			if _, err := g.Row(row); err != nil {
				b.Fatal(err)
			}
		}

		b.StopTimer()
		loads += g.ChunkLoads()
		g.Release()
		closeFn()
		b.StartTimer()
	}

	b.ReportMetric(float64(loads)/float64(b.N), "loads/op")
}
