package results

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// wideStore produces fresh wide chunks on every Load, as a spill store
// decoding batches does: wideCols columns where the first is a repeated
// STRING of wideLines elements, so every row takes wideLines lines.
type wideStore struct {
	rows, lines int
	loads       int
}

const wideCols = 200

func wideFields() []Field {
	fs := []Field{{Name: "arr", Type: TypeString, Repeated: true}}
	for i := 1; i < wideCols; i++ {
		fs = append(fs, Field{Name: fmt.Sprintf("c%d", i), Type: TypeString})
	}

	return fs
}

func (w *wideStore) Load(ci int) ([][]any, error) {
	w.loads++

	rows := make([][]any, w.rows)
	for r := range rows {
		arr := make([]any, w.lines)
		for i := range arr {
			arr[i] = "e"
		}

		row := make([]any, wideCols)
		row[0] = arr

		for c := 1; c < wideCols; c++ {
			row[c] = strings.Repeat("x", 48) + strconv.Itoa(ci)
		}

		rows[r] = row
	}

	return rows, nil
}

func wideGrid(chunks, rows, lines int) (*Grid, *wideStore) {
	st := &wideStore{rows: rows, lines: lines}
	g := NewGrid(wideFields(), st)

	counts := make([]int, rows)
	for i := range counts {
		counts[i] = lines
	}

	for range chunks {
		g.AddChunk(counts)
	}

	g.Finish(nil)

	return g, st
}

// BenchmarkCacheBytesWideRows reads 15 rows of each of 40 wide chunks
// (200 columns, 100 lines per row) and reports the heap the grid retains
// afterwards, which is what its caches hold. Run with -benchtime=1x.
func BenchmarkCacheBytesWideRows(b *testing.B) {
	var retained float64

	var loads int

	var stats CacheStats

	for b.Loop() {
		var m0, m1 runtime.MemStats

		runtime.GC()
		runtime.ReadMemStats(&m0)

		g, st := wideGrid(40, 256, 100)

		for ci := range int64(40) {
			for r := range int64(15) {
				line := (ci*256 + r*17) * 100
				if _, _, err := g.Cell(line, 0); err != nil {
					b.Fatal(err)
				}
			}
		}

		runtime.GC()
		runtime.ReadMemStats(&m1)

		retained, loads, stats = float64(m1.HeapAlloc)-float64(m0.HeapAlloc), st.loads, g.CacheStats()
		runtime.KeepAlive(g)
	}

	b.ReportMetric(retained/(1<<20), "retained-MiB")
	b.ReportMetric(float64(loads), "loads")
	b.ReportMetric(float64(stats.ChunkBytes)/(1<<20), "chunk-MiB")
	b.ReportMetric(float64(stats.RowBytes)/(1<<20), "row-MiB")
}
