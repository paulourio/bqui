package app

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime"
	"sync/atomic"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// Benchmarks of REST results starting from the wire JSON BigQuery sends,
// so the generic JSON decode is part of the measurement. Run them pinned
// to one core, e.g.
//
//	taskset -c 4 go test ./internal/app -run '^$' -bench 'REST' -benchmem -count 6
//
// The retained-heap benchmark reports B/row and objects/row; run it with
// -benchtime=1x.

const (
	restChunkBenchRows = 1024
	// restViewLines is the visible line count of a tall results pane.
	restViewLines = 48
)

// restWirePage is a getQueryResults response body for rows [start, start+n).
func restWirePage(tb testing.TB, start, n int) []byte {
	tb.Helper()

	body, err := json.Marshal(bigquery.GetQueryResultsResponse{
		JobComplete: true, Schema: FakeOrdersSchema(), Rows: fakeOrderRows(start, n),
		TotalRows: uint64(start + n), PageToken: "next",
	})
	if err != nil {
		tb.Fatal(err)
	}

	return body
}

// restWireRows is the "rows" array of rows [start, start+n).
func restWireRows(tb testing.TB, start, n int) []byte {
	tb.Helper()

	raw, err := json.Marshal(fakeOrderRows(start, n))
	if err != nil {
		tb.Fatal(err)
	}

	return raw
}

// decodeGenericPage is the generated client's decode followed by DecodeRows.
func decodeGenericPage(body []byte) ([][]any, error) {
	var resp bigquery.GetQueryResultsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}

	return bq.DecodeRows(resp.Schema.Fields, resp.Rows)
}

// decodeRawPage is ResultPageRaw's parse followed by a RowDecoder.
func decodeRawPage(body []byte) ([][]any, error) {
	page, err := bq.ParseRawPage(body)
	if err != nil {
		return nil, err
	}

	return bq.DecodeRowsJSON(page.Schema.Fields, page.Rows)
}

func decodeGenericRows(fields []*bigquery.TableFieldSchema, raw []byte) ([][]any, error) {
	var rows []*bigquery.TableRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}

	return bq.DecodeRows(fields, rows)
}

// memoryRESTGrid ingests n rows as wire pages into a MemoryStore grid,
// decoding each body with decode.
func memoryRESTGrid(tb testing.TB, n int, decode func([]byte) ([][]any, error)) *results.Grid {
	tb.Helper()

	m := &results.MemoryStore{}
	g := results.NewGrid(results.FieldsFromREST(FakeOrdersSchema().Fields), m)

	for start := 0; start < n; start += restPageRows {
		rows, err := decode(restWirePage(tb, start, min(restPageRows, n-start)))
		if err != nil {
			tb.Fatal(err)
		}

		results.AppendRows(g, m, rows)
	}

	return g
}

// BenchmarkRESTPageFromJSON decodes one 10k-row getQueryResults body.
func BenchmarkRESTPageFromJSON(b *testing.B) {
	body := restWirePage(b, 0, restPageRows)

	for name, decode := range map[string]func([]byte) ([][]any, error){"generic": decodeGenericPage, "raw": decodeRawPage} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				if _, err := decode(body); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkDecodeRESTChunk decodes one 1024-row "rows" array.
func BenchmarkDecodeRESTChunk(b *testing.B) {
	fields := FakeOrdersSchema().Fields
	raw := restWireRows(b, 0, restChunkBenchRows)

	b.Run("generic", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			if _, err := decodeGenericRows(fields, raw); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("raw", func(b *testing.B) {
		dec := bq.NewRowDecoder(fields)

		b.ReportAllocs()

		for b.Loop() {
			if _, err := dec.Decode(raw); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkRESTIngest appends one 10k-row wire page to an empty grid.
func BenchmarkRESTIngest(b *testing.B) {
	body := restWirePage(b, 0, restPageRows)
	fields := results.FieldsFromREST(FakeOrdersSchema().Fields)

	for name, decode := range map[string]func([]byte) ([][]any, error){"memory": decodeGenericPage, "rawmemory": decodeRawPage} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				rows, err := decode(body)
				if err != nil {
					b.Fatal(err)
				}

				m := &results.MemoryStore{}
				results.AppendRows(results.NewGrid(fields, m), m, rows)
			}
		})
	}
}

// retainedHeap is heapDelta with two collections after build: one GC
// leaves sync.Pool victims alive, and encoding/json pools a buffer the
// size of the last page body, which would count as retained rows.
func retainedHeap(build func() any) (bytes, objects float64, keep any) {
	var m0, m1 runtime.MemStats

	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m0)

	keep = build()

	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m1)

	return float64(m1.HeapAlloc) - float64(m0.HeapAlloc), float64(m1.HeapObjects) - float64(m0.HeapObjects), keep
}

// BenchmarkRetainedHeapRESTSizes reports the heap a REST grid retains
// after ingesting 10k, 100k and 1M rows of wire pages.
func BenchmarkRetainedHeapRESTSizes(b *testing.B) {
	for _, n := range []int{10_000, 100_000, 1_000_000} {
		for _, v := range []struct {
			name   string
			decode func([]byte) ([][]any, error)
		}{{"memory", decodeGenericPage}, {"rawmemory", decodeRawPage}} {
			b.Run(fmt.Sprintf("%s/%dk", v.name, n/1000), func(b *testing.B) {
				var bytes, objects float64

				for b.Loop() {
					var keep any

					bytes, objects, keep = retainedHeap(func() any { return memoryRESTGrid(b, n, v.decode) })
					runtime.KeepAlive(keep)
				}

				b.ReportMetric(bytes/float64(n), "B/row")
				b.ReportMetric(objects/float64(n), "objects/row")
			})
		}
	}
}

// benchRESTViewport scrolls a 200k-row REST grid, randomly or
// sequentially, as gridSource does.
func benchRESTViewport(b *testing.B, g *results.Grid, random bool) {
	b.Helper()

	_, lines, _ := g.Size()
	cols := g.Columns()
	rng := rand.New(rand.NewPCG(1, 2))

	var first int64

	b.ReportAllocs()

	for b.Loop() {
		if random {
			first = rng.Int64N(lines - restViewLines)
		} else {
			first = (first + restViewLines - 3) % (lines - restViewLines)
		}

		benchSink += viewport(g, cols, first, restViewLines)
	}
}

func BenchmarkRESTViewport(b *testing.B) {
	g := memoryRESTGrid(b, benchRows, decodeGenericPage)

	b.Run("memory/random", func(b *testing.B) { benchRESTViewport(b, g, true) })
	b.Run("memory/sequential", func(b *testing.B) { benchRESTViewport(b, g, false) })

	sg := spillRESTGrid(b, benchRows)

	for _, random := range []bool{true, false} {
		name := map[bool]string{true: "spill/random", false: "spill/sequential"}[random]

		b.Run(name, func(b *testing.B) {
			sg.loads.Store(0)
			benchRESTViewport(b, sg.g, random)
			b.ReportMetric(float64(sg.loads.Load())/float64(b.N), "loads/op")

			st := sg.g.CacheStats()
			b.ReportMetric(float64(st.ChunkBytes+st.RowBytes)/(1<<20), "cache-MiB")
		})
	}

	_ = sg.sink.spill.Close()
}

// spilledREST is a REST grid built by the production sink, with its
// chunk decodes counted.
type spilledREST struct {
	g     *results.Grid
	sink  restSink
	loads *atomic.Int64
}

// spillRESTGrid ingests n rows as wire pages through restSink's spill
// path, as restResult does; loads counts chunk decodes after ingest.
func spillRESTGrid(tb testing.TB, n int) spilledREST {
	tb.Helper()

	schema := FakeOrdersSchema().Fields
	dec := bq.NewRowDecoder(schema)
	loads := new(atomic.Int64)

	spill, err := results.NewSpillStore(tb.TempDir(), func(raw []byte) ([][]any, error) {
		loads.Add(1)

		return dec.Decode(raw)
	})
	if err != nil {
		tb.Fatal(err)
	}

	sink := restSink{g: results.NewGrid(results.FieldsFromREST(schema), spill), spill: spill, dec: dec}

	for start := 0; start < n; start += restPageRows {
		page, err := bq.ParseRawPage(restWirePage(tb, start, min(restPageRows, n-start)))
		if err != nil {
			tb.Fatal(err)
		}

		if _, err := sink.appendPage(page.Rows); err != nil {
			tb.Fatal(err)
		}
	}

	loads.Store(0)

	return spilledREST{g: sink.g, sink: sink, loads: loads}
}

// BenchmarkRESTSpillIngest appends one 10k-row wire page to an empty
// spilled grid: parse, split, count lines, write.
func BenchmarkRESTSpillIngest(b *testing.B) {
	body := restWirePage(b, 0, restPageRows)
	fields := results.FieldsFromREST(FakeOrdersSchema().Fields)
	schema := FakeOrdersSchema().Fields
	dir := b.TempDir()

	b.ReportAllocs()

	for b.Loop() {
		page, err := bq.ParseRawPage(body)
		if err != nil {
			b.Fatal(err)
		}

		sink := newRESTSink(dir, fields, schema, slog.New(slog.DiscardHandler))
		if _, err := sink.appendPage(page.Rows); err != nil {
			b.Fatal(err)
		}

		_ = sink.spill.Close()
	}
}

// BenchmarkRetainedHeapRESTSpill reports the heap a spilled REST grid
// retains after ingest ("ingested") and after reading every row once
// ("scanned", the chunk cache full), plus the spill file size.
func BenchmarkRetainedHeapRESTSpill(b *testing.B) {
	for _, n := range []int{10_000, 100_000, 1_000_000} {
		for _, scan := range []bool{false, true} {
			name := fmt.Sprintf("%s/%dk", map[bool]string{false: "ingested", true: "scanned"}[scan], n/1000)

			b.Run(name, func(b *testing.B) {
				var (
					bytes, objects float64
					spilled        int64
				)

				for b.Loop() {
					var keep any

					bytes, objects, keep = retainedHeap(func() any {
						sg := spillRESTGrid(b, n)
						if scan {
							scanRows(b, sg.g, n)
						}

						return sg
					})

					sg, _ := keep.(spilledREST)
					spilled = sg.sink.spill.Bytes()
					_ = sg.sink.spill.Close()
				}

				b.ReportMetric(bytes/float64(n), "B/row")
				b.ReportMetric(objects/float64(n), "objects/row")
				b.ReportMetric(float64(spilled)/float64(n), "spill-B/row")
			})
		}
	}
}

func scanRows(tb testing.TB, g *results.Grid, n int) {
	tb.Helper()

	for i := range int64(n) {
		if _, err := g.Row(i); err != nil {
			tb.Fatal(err)
		}
	}
}

// BenchmarkRESTChunkLoad reads and decodes one spilled 1024-row chunk,
// the work of a chunk cache miss.
func BenchmarkRESTChunkLoad(b *testing.B) {
	sg := spillRESTGrid(b, restPageRows)

	b.ReportAllocs()

	for b.Loop() {
		if _, err := sg.sink.spill.Load(3); err != nil {
			b.Fatal(err)
		}
	}

	_ = sg.sink.spill.Close()
}
