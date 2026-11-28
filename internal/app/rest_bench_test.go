package app

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"runtime"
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
}
