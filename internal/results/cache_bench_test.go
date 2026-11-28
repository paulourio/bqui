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
	return wideGridIn(chunkBudget, rowBudget, chunks, rows, lines)
}

// wideGridIn is wideGrid with caches in the given budgets.
func wideGridIn(cb *budget[int, [][]any], rb *budget[int64, *renderedRow], chunks, rows, lines int) (*Grid, *wideStore) {
	st := &wideStore{rows: rows, lines: lines}
	g := newGridIn(wideFields(), st, cb, rb)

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

// readWide reads 15 rows of each chunk of a wideGrid(40, 256, 100), as
// BenchmarkCacheBytesWideRows does.
func readWide(b *testing.B, g *Grid) {
	b.Helper()

	for ci := range int64(40) {
		for r := range int64(15) {
			if _, _, err := g.Cell((ci*256+r*17)*100, 0); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkCacheBytesGrids opens N wide grids, reads each as
// BenchmarkCacheBytesWideRows does, and reports what their caches hold
// together (cache-MiB, the deterministic estimate, and retained-MiB, the
// heap after GC) and the chunk loads. reread-loads counts the loads when
// the first grid's last 10 chunks are read again (through Row, which
// skips the row cache) after the other grids: the regime a shared cache
// budget makes worse. Run with -benchtime=1x.
func BenchmarkCacheBytesGrids(b *testing.B) {
	for _, n := range []int{1, 2, 4} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			var retained, cache float64

			var loads, reread int

			for b.Loop() {
				var m0, m1 runtime.MemStats

				runtime.GC()
				runtime.GC()
				runtime.ReadMemStats(&m0)

				grids := make([]*Grid, n)
				stores := make([]*wideStore, n)

				for i := range grids {
					grids[i], stores[i] = wideGrid(40, 256, 100)
					readWide(b, grids[i])
				}

				before := stores[0].loads

				for ci := range int64(10) {
					if _, err := grids[0].Row((30 + ci) * 256); err != nil {
						b.Fatal(err)
					}
				}

				runtime.GC()
				runtime.ReadMemStats(&m1)

				retained = float64(m1.HeapAlloc) - float64(m0.HeapAlloc)
				cache, loads, reread = 0, 0, stores[0].loads-before

				for i, g := range grids {
					st := g.CacheStats()
					cache += float64(st.ChunkBytes + st.RowBytes)
					loads += stores[i].loads
				}

				runtime.KeepAlive(grids)
				releaseGrids(grids)
			}

			b.ReportMetric(retained/(1<<20), "retained-MiB")
			b.ReportMetric(cache/(1<<20), "cache-MiB")
			b.ReportMetric(float64(loads), "loads")
			b.ReportMetric(float64(reread), "reread-loads")
		})
	}
}

// releaseGrids returns the grids' share of the process budgets before the
// next iteration.
func releaseGrids(grids []*Grid) {
	for _, g := range grids {
		g.Release()
	}
}
