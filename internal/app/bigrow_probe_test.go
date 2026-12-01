package app

// Probes of results whose rows are very large (megabytes, deeply nested).
// They measure the current behavior before any change, so they assert
// nothing about the bounds: each probe logs one "BIGROW {json}" line.
//
// The probes write hundreds of MiB of spill, so they are skipped unless
// BQUI_BIGROW=1:
//
//	BQUI_BIGROW=1 go test ./internal/app -run 'BigRowProbe' -v -count=1
//
// The wall-clock benchmarks need an idle host, pinned to one core:
//
//	taskset -c 4 go test ./internal/app -run '^$' -bench 'BigRow' -benchmem -count 6

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
)

func needBigRowProbes(tb testing.TB) {
	tb.Helper()

	if os.Getenv("BQUI_BIGROW") != "1" {
		tb.Skip("set BQUI_BIGROW=1 to run the big-row probes")
	}
}

func logProbe(tb testing.TB, v any) {
	tb.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		tb.Fatal(err)
	}

	tb.Logf("BIGROW %s", b)
}

// ---- Row shapes -------------------------------------------------------

// bigRowShape is one row shape: a schema and a single row in the
// bq.DecodeRows value conventions.
type bigRowShape struct {
	name   string
	fields []results.Field
	row    []any
}

func strField(name string) results.Field {
	return results.Field{Name: name, Type: results.TypeString}
}

func structField(name string, repeated bool, children []results.Field) results.Field {
	return results.Field{Name: name, Type: results.TypeStruct, Repeated: repeated, Fields: children}
}

func strFields(prefix string, n int) []results.Field {
	fs := make([]results.Field, n)
	for i := range fs {
		fs[i] = strField(prefix + strconv.Itoa(i))
	}

	return fs
}

func strValues(n, size, seed int) []any {
	vs := make([]any, n)
	for i := range vs {
		vs[i] = fixedString(size, seed+i)
	}

	return vs
}

// fixedString is a size-byte string that differs per seed (no sharing).
func fixedString(size, seed int) string {
	s := strconv.Itoa(seed)
	if len(s) >= size {
		return s[:size]
	}

	return s + strings.Repeat("x", size-len(s))
}

// bigRowShapes are the shapes the probes compare:
//
//   - typical: ten short scalars (the null control).
//   - blob: one 10 MiB string, a single line.
//   - long_array: an array of 100k five-field structs (about 10 MB),
//     far past MaxLinesPerRow.
//   - nested_wide: 5k elements of a struct of 10 structs of 20 strings
//     (200 leaves, about 8 MB), every cell filled.
//   - wide_sparse: 500 scalar columns beside one 10k-element string array
//     (under 1 MB), so nearly every cell is blank.
func bigRowShapes() []bigRowShape {
	id := results.Field{Name: "id", Type: results.TypeInt64}

	typical := bigRowShape{name: "typical", fields: append([]results.Field{id}, strFields("c", 10)...)}
	typical.row = append([]any{int64(1)}, strValues(10, 10, 0)...)

	blob := bigRowShape{name: "blob", fields: []results.Field{id, strField("payload")}}
	blob.row = []any{int64(1), fixedString(10<<20, 0)}

	const longElems = 100_000

	longItems := make([]any, longElems)
	for i := range longItems {
		longItems[i] = strValues(5, 20, i*5)
	}

	long := bigRowShape{name: "long_array", fields: []results.Field{id, structField("items", true, strFields("f", 5))}}
	long.row = []any{int64(1), longItems}

	const wideElems, groups, perGroup = 5_000, 10, 20

	groupFields := make([]results.Field, groups)
	for g := range groupFields {
		groupFields[g] = structField("g"+strconv.Itoa(g), false, strFields("f", perGroup))
	}

	wideItems := make([]any, wideElems)
	for i := range wideItems {
		gs := make([]any, groups)
		for g := range gs {
			gs[g] = strValues(perGroup, 8, (i*groups+g)*perGroup)
		}

		wideItems[i] = gs
	}

	wide := bigRowShape{name: "nested_wide", fields: []results.Field{id, structField("items", true, groupFields)}}
	wide.row = []any{int64(1), wideItems}

	const sparseCols, sparseElems = 500, 10_000

	tags := results.Field{Name: "tags", Type: results.TypeString, Repeated: true}
	sparse := bigRowShape{name: "wide_sparse", fields: append(append([]results.Field{id}, strFields("c", sparseCols)...), tags)}
	sparse.row = append(append([]any{int64(1)}, strValues(sparseCols, 8, 0)...), strValues(sparseElems, 8, sparseCols))

	return []bigRowShape{typical, blob, long, wide, sparse}
}

// ---- REST encoding ----------------------------------------------------

func restSchema(fs []results.Field) []*bigquery.TableFieldSchema {
	out := make([]*bigquery.TableFieldSchema, len(fs))

	for i, f := range fs {
		s := &bigquery.TableFieldSchema{Name: f.Name, Mode: "NULLABLE"}
		if f.Repeated {
			s.Mode = "REPEATED"
		}

		switch f.Type {
		case results.TypeInt64:
			s.Type = "INTEGER"
		case results.TypeStruct:
			s.Type, s.Fields = "RECORD", restSchema(f.Fields)
		default:
			s.Type = "STRING"
		}

		out[i] = s
	}

	return out
}

// restValue is a value in the getQueryResults f/v JSON form.
func restValue(f results.Field, v any) any {
	if f.Repeated {
		items, _ := v.([]any)
		out := make([]any, len(items))

		for i, it := range items {
			out[i] = map[string]any{"v": restElem(f, it)}
		}

		return out
	}

	return restElem(f, v)
}

func restElem(f results.Field, v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case int64:
		return strconv.FormatInt(x, 10)
	case string:
		return x
	case []any:
		cells := make([]any, len(f.Fields))
		for i, c := range f.Fields {
			cells[i] = map[string]any{"v": restValue(c, x[i])}
		}

		return map[string]any{"f": cells}
	}

	panic(fmt.Sprintf("restElem: %T", v))
}

// restRowsJSON is the "rows" array holding row n times.
func restRowsJSON(tb testing.TB, fs []results.Field, row []any, n int) []byte {
	tb.Helper()

	one, err := json.Marshal(restElem(results.Field{Fields: fs}, row))
	if err != nil {
		tb.Fatal(err)
	}

	var buf bytes.Buffer

	buf.WriteByte('[')

	for i := range n {
		if i > 0 {
			buf.WriteByte(',')
		}

		buf.Write(one)
	}

	buf.WriteByte(']')

	return buf.Bytes()
}

// ---- Arrow encoding ---------------------------------------------------

func arrowType(f results.Field) arrow.DataType {
	var t arrow.DataType

	switch f.Type {
	case results.TypeInt64:
		t = arrow.PrimitiveTypes.Int64
	case results.TypeStruct:
		children := make([]arrow.Field, len(f.Fields))
		for i, c := range f.Fields {
			children[i] = arrow.Field{Name: c.Name, Type: arrowType(c), Nullable: true}
		}

		t = arrow.StructOf(children...)
	default:
		t = arrow.BinaryTypes.String
	}

	if f.Repeated {
		return arrow.ListOf(t)
	}

	return t
}

func appendArrow(b array.Builder, f results.Field, v any) {
	if !f.Repeated {
		appendArrowElem(b, f, v)

		return
	}

	lb, _ := b.(*array.ListBuilder)
	items, _ := v.([]any)

	lb.Append(true)

	for _, it := range items {
		appendArrowElem(lb.ValueBuilder(), f, it)
	}
}

func appendArrowElem(b array.Builder, f results.Field, v any) {
	if v == nil {
		b.AppendNull()

		return
	}

	switch x := b.(type) {
	case *array.Int64Builder:
		x.Append(v.(int64)) //nolint:forcetypeassert // fixture shapes match the schema
	case *array.StringBuilder:
		x.Append(v.(string)) //nolint:forcetypeassert // fixture shapes match the schema
	case *array.StructBuilder:
		x.Append(true)

		vals, _ := v.([]any)
		for i, c := range f.Fields {
			appendArrow(x.FieldBuilder(i), c, vals[i])
		}
	default:
		panic(fmt.Sprintf("appendArrowElem: %T", b))
	}
}

// arrowBatch is an Arrow IPC stream holding row n times, as the Storage
// Read API would send it.
func arrowBatch(tb testing.TB, fs []results.Field, row []any, n int) []byte {
	tb.Helper()

	afs := make([]arrow.Field, len(fs))
	for i, f := range fs {
		afs[i] = arrow.Field{Name: f.Name, Type: arrowType(f), Nullable: true}
	}

	schema := arrow.NewSchema(afs, nil)

	rb := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer rb.Release()

	for range n {
		for i, f := range fs {
			appendArrow(rb.Field(i), f, row[i])
		}
	}

	rec := rb.NewRecordBatch()
	defer rec.Release()

	var buf bytes.Buffer

	w := ipc.NewWriter(&buf, ipc.WithSchema(schema))
	if err := w.Write(rec); err != nil {
		tb.Fatal(err)
	}

	if err := w.Close(); err != nil {
		tb.Fatal(err)
	}

	return buf.Bytes()
}

// arrowChunks is a ChunkStore of Arrow batches decoded on every Load, as
// a spill file is: the grid caches its chunks.
type arrowChunks struct {
	fields []results.Field
	dec    *arrowStorage
	raws   [][]byte
}

func (a arrowChunks) Load(i int) ([][]any, error) {
	return a.dec.DecodeRows(a.fields, a.raws[i])
}

// LoadRecord serves the chunks as records, as the app's Storage spill
// store does, so the grid caches records and builds rows in blocks.
func (a arrowChunks) LoadRecord(i int) (arrow.RecordBatch, error) {
	return a.dec.DecodeRecord(a.raws[i])
}

// arrowGrid is a grid of chunks copies of row, each its own Arrow chunk
// (and so its own cache entry), line counts taken from Arrow as at ingest.
func arrowGrid(tb testing.TB, fs []results.Field, row []any, chunks int) *results.Grid {
	tb.Helper()

	return arrowGridOf(tb, fs, row, chunks, 1)
}

// arrowGridOf is arrowGrid with perChunk copies of row in each chunk.
func arrowGridOf(tb testing.TB, fs []results.Field, row []any, chunks, perChunk int) *results.Grid {
	tb.Helper()

	dec := &arrowStorage{mem: memory.DefaultAllocator}
	store := arrowChunks{fields: fs, dec: dec}

	raw := arrowBatch(tb, fs, row, perChunk)
	for range chunks {
		store.raws = append(store.raws, raw)
	}

	g := results.NewGrid(fs, store)

	for range chunks {
		rec, err := dec.DecodeRecord(raw)
		if err != nil {
			tb.Fatal(err)
		}

		counts, err := results.RecordLines(fs, rec)
		rec.Release()

		if err != nil {
			tb.Fatal(err)
		}

		g.AddChunk(counts)
	}

	g.Finish(nil)

	return g
}

// ---- Measurement helpers ----------------------------------------------

// allocated returns the bytes fn allocates on the heap.
func allocated(fn func()) int64 {
	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)

	return int64(after.TotalAlloc - before.TotalAlloc)
}

// retained returns the live heap fn's result keeps.
func retained(fn func() any) int64 {
	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)

	v := fn()

	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(v)

	return int64(after.HeapAlloc) - int64(before.HeapAlloc)
}

func countNodes(ns []results.ValueNode) int {
	n := len(ns)
	for _, c := range ns {
		n += countNodes(c.Children)
	}

	return n
}

// ---- Probe: layout, render and cache cost per shape --------------------

// TestBigRowProbeLayout measures, per row shape, the wire sizes, the
// decoded and rendered sizes, what the grid caches keep, and the
// inspector tree.
func TestBigRowProbeLayout(t *testing.T) {
	needBigRowProbes(t)

	const rowCacheBudget, chunkCacheBudget = 32 << 20, 128 << 20

	for _, s := range bigRowShapes() {
		schema := restSchema(s.fields)
		restJSON := restRowsJSON(t, s.fields, s.row, 1)
		arrowRaw := arrowBatch(t, s.fields, s.row, 1)

		var generic []*bigquery.TableRow
		if err := json.Unmarshal(restJSON, &generic); err != nil {
			t.Fatal(err)
		}

		rawDecodeAlloc := allocated(func() {
			if _, err := bq.NewRowDecoder(schema).Decode(restJSON); err != nil {
				t.Fatal(err)
			}
		})
		genericDecodeAlloc := allocated(func() {
			if _, err := bq.DecodeRows(schema, generic); err != nil {
				t.Fatal(err)
			}
		})
		genericTree := retained(func() any {
			var rows []*bigquery.TableRow
			if err := json.Unmarshal(restJSON, &rows); err != nil {
				t.Fatal(err)
			}

			return rows
		})
		decodedHeap := retained(func() any {
			rows, err := bq.NewRowDecoder(schema).Decode(restJSON)
			if err != nil {
				t.Fatal(err)
			}

			return rows
		})

		lines := results.Lines(s.fields, s.row)
		leaves := len(results.Leaves(s.fields))

		var cells [][]results.Cell

		renderAlloc := allocated(func() { cells = results.Render(s.fields, s.row) })
		renderHeap := retained(func() any { return results.Render(s.fields, s.row) })

		nonBlank := 0

		for _, col := range cells {
			for _, c := range col {
				if c.Kind != results.Blank {
					nonBlank++
				}
			}
		}

		// Two copies of the row in two chunks, both read: what the caches
		// keep against their budgets.
		g := arrowGrid(t, s.fields, s.row, 2)
		_, gridLines, _ := g.Size()

		if _, _, err := g.LineCells(0, nil); err != nil {
			t.Fatal(err)
		}

		if _, _, err := g.LineCells(gridLines-1, nil); err != nil {
			t.Fatal(err)
		}

		st := g.CacheStats()
		g.Release()

		var nodes int

		treeAlloc := allocated(func() { nodes = countNodes(results.Tree(s.fields, s.row)) })

		logProbe(t, map[string]any{
			"probe": "layout", "shape": s.name,
			"rest_json_bytes": len(restJSON), "arrow_ipc_bytes": len(arrowRaw),
			"generic_tree_heap": genericTree, "generic_decode_alloc": genericDecodeAlloc,
			"raw_decode_alloc": rawDecodeAlloc, "decoded_heap": decodedHeap,
			"lines": lines, "lines_capped": lines == results.MaxLinesPerRow, "leaves": leaves,
			"cells": leaves * lines, "non_blank_cells": nonBlank,
			"render_alloc": renderAlloc, "render_heap": renderHeap,
			"row_cache_bytes": st.RowBytes, "row_cache_entries": st.RowEntries,
			"row_cache_over_budget": st.RowBytes > rowCacheBudget,
			"chunk_cache_bytes":     st.ChunkBytes, "chunk_cache_entries": st.ChunkEntries,
			"chunk_cache_over_budget": st.ChunkBytes > chunkCacheBudget,
			"tree_nodes":              nodes, "tree_alloc": treeAlloc,
		})
	}
}

// ---- Probe: how much a run fetches before it pauses --------------------

// bigRowBackend answers one query whose rows are each one rowBytes
// string: over REST one row per page (BigQuery's response size limit
// allows no more), or as a destination table for the Storage path.
type bigRowBackend struct {
	rows     int
	rowBytes int
	storage  bool
	pages    atomic.Int64
	served   atomic.Int64
}

var bigRowSchema = &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
	{Name: "id", Type: "INTEGER"}, {Name: "payload", Type: "STRING"},
}}

func (b *bigRowBackend) row(i int) *bigquery.TableRow {
	return &bigquery.TableRow{F: []*bigquery.TableCell{{V: strconv.Itoa(i)}, {V: fixedString(b.rowBytes, i)}}}
}

func (b *bigRowBackend) Query(_ context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	job := bq.JobRef{Project: FakeProject, JobID: "job_bigrow", Location: "US"}
	if req.OnJob != nil {
		req.OnJob(job)
	}

	res := &bq.QueryResult{Job: &job, Statement: "SELECT", Schema: bigRowSchema, TotalRows: uint64(b.rows)}
	if b.storage {
		res.Destination = &bq.TableRef{Project: FakeProject, Dataset: "_anon", Table: "bigrow"}

		return res, nil
	}

	first, err := bq.EncodeRows([]*bigquery.TableRow{b.row(0)})
	if err != nil {
		return nil, err
	}

	res.RawRows, res.PageToken = first, "1"
	b.served.Add(int64(b.rowBytes))

	return res, nil
}

func (*bigRowBackend) CancelJob(context.Context, bq.JobRef) error { return nil }

func (b *bigRowBackend) ResultPage(_ context.Context, _ bq.JobRef, token string, _ int64) (*bigquery.GetQueryResultsResponse, error) {
	i, err := strconv.Atoi(token)
	if err != nil {
		return nil, err
	}

	b.pages.Add(1)
	b.served.Add(int64(b.rowBytes))

	resp := &bigquery.GetQueryResultsResponse{
		JobComplete: true, Schema: bigRowSchema, Rows: []*bigquery.TableRow{b.row(i)}, TotalRows: uint64(b.rows),
	}
	if i+1 < b.rows {
		resp.PageToken = strconv.Itoa(i + 1)
	}

	return resp, nil
}

// bigRowSession streams the backend's rows, one row per batch. Batches are
// opaque bytes of the row's size; line counts come at ingest without a
// decode, as from Arrow.
type bigRowSession struct{ b *bigRowBackend }

func (s bigRowSession) RawBatches(ctx context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	blob := bytes.Repeat([]byte{'x'}, s.b.rowBytes)

	return func(yield func(bqstorage.RawBatch, error) bool) {
		for range s.b.rows {
			if ctx.Err() != nil {
				yield(bqstorage.RawBatch{}, ctx.Err())

				return
			}

			s.b.pages.Add(1)
			s.b.served.Add(int64(len(blob)))

			if !yield(bqstorage.RawBatch{Rows: 1, Data: blob}, nil) {
				return
			}
		}
	}
}

func (bigRowSession) LineCounts([]results.Field, []byte) ([]int, error) { return []int{1}, nil }

func (bigRowSession) DecodeRows(fields []results.Field, _ []byte) ([][]any, error) {
	return [][]any{make([]any, len(fields))}, nil
}

func (bigRowSession) DecodeRecord([]byte) (arrow.RecordBatch, error) {
	return nil, errors.New("bigrow: no Arrow records")
}

func (bigRowSession) Schema() *arrow.Schema   { return nil }
func (s bigRowSession) EstimatedRows() int64  { return int64(s.b.rows) }
func (s bigRowSession) EstimatedBytes() int64 { return int64(s.b.rows) * int64(s.b.rowBytes) }

// TestBigRowProbeFetch measures how many rows and bytes a run fetches
// before it first pauses for demand (or stops), per row size and path.
func TestBigRowProbeFetch(t *testing.T) {
	needBigRowProbes(t)

	cases := []struct {
		name     string
		rows     int
		rowBytes int
		maxSpill int64 // 0: the default cap
		storage  bool
	}{
		{"storage_1KiB", 50_000, 1 << 10, 0, true},
		{"storage_100KiB", 20_000, 100 << 10, 0, true},
		{"storage_10MiB_cap256MiB", 1_000, 10 << 20, 256 << 20, true},
		{"rest_1KiB", 50_000, 1 << 10, 0, false},
		{"rest_10MiB_cap256MiB", 1_000, 10 << 20, 256 << 20, false},
	}

	for _, c := range cases {
		be := &bigRowBackend{rows: c.rows, rowBytes: c.rowBytes, storage: c.storage}
		opts := RunnerOptions{
			Backend: be, Metadata: &FakeBackend{}, Post: func(fn func()) { fn() },
			SpillDir: t.TempDir(), MaxSpillBytes: c.maxSpill,
		}

		if c.storage {
			opts.Storage = func(context.Context, bq.TableRef) (StorageSession, error) { return bigRowSession{be}, nil }
		}

		r := NewRunner(opts).Start(bq.QueryRequest{SQL: "SELECT * FROM bigrow"})
		s := wait(t, r)

		if s.Err != nil {
			t.Fatalf("%s: %v", c.name, s.Err)
		}

		// Settled: paused for demand, or the fetcher ended.
		waitFor(t, func() bool { return !r.Snapshot().LoadingMore })

		s = r.Snapshot()
		rows, _, _ := s.Grid.Size()

		r.mu.Lock()
		spilled := int64(0)
		if r.spill != nil {
			spilled = r.spill.Bytes()
		}
		r.mu.Unlock()

		capBytes := c.maxSpill
		if capBytes == 0 {
			capBytes = defaultMaxSpillBytes
		}

		logProbe(t, map[string]any{
			"probe": "fetch", "case": c.name, "row_bytes": c.rowBytes, "total_rows": c.rows,
			"fetch_window_rows": DefaultFetchWindow, "spill_cap": capBytes,
			"rows_loaded": rows, "fetches": be.pages.Load(), "bytes_served": be.served.Load(),
			"spill_bytes": spilled, "paused_for_demand": s.More, "truncated": s.Truncated,
			"rows_at_default_cap": defaultMaxSpillBytes / int64(c.rowBytes),
		})

		r.Close()
	}
}

// ---- Benchmarks: wall clock per shape ----------------------------------

// BenchmarkBigRow times, per shape: rendering a row, counting its lines
// from Arrow (ingest), decoding it on a cache miss (Arrow and REST JSON),
// building the inspector tree, and one scroll frame of 50 lines across
// the boundary of two such rows once the caches are warm.
func BenchmarkBigRow(b *testing.B) {
	for _, s := range bigRowShapes() {
		schema := restSchema(s.fields)
		restJSON := restRowsJSON(b, s.fields, s.row, 1)
		arrowRaw := arrowBatch(b, s.fields, s.row, 1)
		dec := &arrowStorage{mem: memory.DefaultAllocator}

		b.Run(s.name+"/render", func(b *testing.B) {
			for b.Loop() {
				results.Render(s.fields, s.row)
			}
		})

		b.Run(s.name+"/lines_arrow", func(b *testing.B) {
			for b.Loop() {
				rec, err := dec.DecodeRecord(arrowRaw)
				if err != nil {
					b.Fatal(err)
				}

				if _, err := results.RecordLines(s.fields, rec); err != nil {
					b.Fatal(err)
				}

				rec.Release()
			}
		})

		b.Run(s.name+"/decode_arrow", func(b *testing.B) {
			for b.Loop() {
				if _, err := dec.DecodeRows(s.fields, arrowRaw); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run(s.name+"/decode_json", func(b *testing.B) {
			rd := bq.NewRowDecoder(schema)

			for b.Loop() {
				if _, err := rd.Decode(restJSON); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run(s.name+"/tree", func(b *testing.B) {
			for b.Loop() {
				results.Tree(s.fields, s.row)
			}
		})

		b.Run(s.name+"/frame_boundary", func(b *testing.B) {
			g := arrowGrid(b, s.fields, s.row, 2)
			defer g.Release()

			mid, err := g.FirstLine(1)
			if err != nil {
				b.Fatal(err)
			}

			_, total, _ := g.Size()
			lo, hi := max(0, mid-25), min(total, mid+25)

			var dst []results.Cell

			frame := func() {
				for line := lo; line < hi; line++ {
					if dst, _, err = g.LineCells(line, dst); err != nil {
						b.Fatal(err)
					}
				}
			}

			frame() // warm the caches

			for b.Loop() {
				frame()
			}
		})
	}
}
