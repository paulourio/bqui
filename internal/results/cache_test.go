package results

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"testing"
)

func TestChunkCacheByteBound(t *testing.T) {
	g, _ := wideGrid(40, 512, 2) // ~8 MB per chunk

	var maxEntry int64

	for ci := range int64(40) {
		if _, err := g.Row(ci * 512); err != nil {
			t.Fatal(err)
		}

		st := g.CacheStats()
		if st.ChunkEntries > minChunkCache && st.ChunkBytes > chunkCacheBytes {
			t.Fatalf("chunk %d: %d entries hold %d B, budget %d", ci, st.ChunkEntries, st.ChunkBytes, chunkCacheBytes)
		}

		maxEntry = max(maxEntry, st.ChunkBytes/int64(st.ChunkEntries))
	}

	if st := g.CacheStats(); st.ChunkEntries >= defaultChunkCache {
		t.Fatalf("%d chunks of ~%d B cached; the byte budget never applied", st.ChunkEntries, maxEntry)
	}

	// One chunk larger than the budget still keeps the minimum entries.
	big, _ := wideGrid(4, 400, MaxLinesPerRow)
	for ci := range int64(4) {
		if _, err := big.Row(ci * 400); err != nil {
			t.Fatal(err)
		}
	}

	if st := big.CacheStats(); st.ChunkEntries != minChunkCache {
		t.Fatalf("oversized chunks: %d entries, want %d", st.ChunkEntries, minChunkCache)
	}
}

func TestRowCacheByteBound(t *testing.T) {
	g, _ := denseGrid(1, 64, 1000) // 200 cols x 1000 lines = 4.8 MB per row

	for r := range int64(20) {
		if _, _, err := g.Cell(r*1000, 0); err != nil {
			t.Fatal(err)
		}

		if st := g.CacheStats(); st.RowEntries > minRowCache && st.RowBytes > rowCacheBytes {
			t.Fatalf("row %d: %d rows hold %d B, budget %d", r, st.RowEntries, st.RowBytes, rowCacheBytes)
		}
	}

	if st := g.CacheStats(); st.RowEntries >= 20 {
		t.Fatalf("%d rows cached; the byte budget never applied", st.RowEntries)
	}

	huge, _ := denseGrid(1, 3, MaxLinesPerRow) // one row alone exceeds the budget
	for _, line := range []int64{0, MaxLinesPerRow, 2 * MaxLinesPerRow} {
		if _, _, err := huge.Cell(line, 0); err != nil {
			t.Fatal(err)
		}
	}

	if st := huge.CacheStats(); st.RowEntries != minRowCache || st.RowBytes <= rowCacheBytes {
		t.Fatalf("huge rows: %d entries, %d B; want %d entries over budget", st.RowEntries, st.RowBytes, minRowCache)
	}
}

func TestMemoryStoreBypassesChunkCache(t *testing.T) {
	g, lines := buildGrid(t, 3*ChunkRows)
	for line := range lines {
		if _, _, err := g.Cell(line, 0); err != nil {
			t.Fatal(err)
		}
	}

	if st := g.CacheStats(); st.ChunkEntries != 0 || st.ChunkBytes != 0 {
		t.Fatalf("resident chunks cached: %+v", st)
	}
}

func TestRowsBytesDeterministic(t *testing.T) {
	g := &lineGen{rng: rand.New(rand.NewPCG(21, 22)), tb: t}

	fields := make([]Field, 6)
	for i := range fields {
		fields[i] = g.field(fmt.Sprintf("f%d", i), 1)
	}

	rec := g.record(fields, 2000)
	defer rec.Release()

	var m0, m1 runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&m0)

	rows, err := RowsFromRecord(fields, rec)
	if err != nil {
		t.Fatal(err)
	}

	runtime.GC()
	runtime.ReadMemStats(&m1)

	measured := float64(m1.HeapAlloc) - float64(m0.HeapAlloc)
	est := rowsBytes(rows)

	runtime.KeepAlive(rows)

	if again, _ := RowsFromRecord(fields, rec); rowsBytes(again) != est {
		t.Fatalf("rowsBytes not deterministic: %d vs %d", rowsBytes(again), est)
	}

	ratio := float64(est) / measured
	t.Logf("estimate %d B, measured %.0f B (ratio %.2f)", est, measured, ratio)

	if ratio < 0.5 || ratio > 2 {
		t.Fatalf("estimate %d B vs measured %.0f B (ratio %.2f)", est, measured, ratio)
	}
}
