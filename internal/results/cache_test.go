package results

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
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

	if st, n := g.CacheStats(), g.ChunkLoads(); st.ChunkEntries != 0 || st.ChunkBytes != 0 || n != 0 {
		t.Fatalf("resident chunks cached (%+v) or counted (%d loads)", st, n)
	}
}

// TestGridCountsChunkLoads checks that ChunkLoads counts exactly the loads
// from the store: misses and reads after Release, not cache hits.
func TestGridCountsChunkLoads(t *testing.T) {
	g, st := wideGridIn(newBudget[int, *chunk](1<<40), newBudget[int64, *renderedRow](1<<40), 3, 4, 1)

	check := func(step string, want int64) {
		t.Helper()

		if got := g.ChunkLoads(); got != want || int64(st.loads) != want {
			t.Fatalf("%s: ChunkLoads %d, store loads %d, want %d", step, got, st.loads, want)
		}
	}

	check("new grid", 0)

	for _, row := range []int64{0, 4, 1, 5, 3} { // chunks 0, 1, 0, 1, 0
		if _, err := g.Row(row); err != nil {
			t.Fatal(err)
		}
	}

	check("two misses and three hits", 2)

	if _, _, err := g.Cell(8, 0); err != nil { // chunk 2 through the row cache
		t.Fatal(err)
	}

	check("a third chunk", 3)

	g.Release()

	for range 2 {
		if _, err := g.Row(0); err != nil {
			t.Fatal(err)
		}
	}

	check("two reads after Release", 5)

	if s := g.CacheStats(); s.ChunkEntries != 0 || s.ChunkBytes != 0 {
		t.Fatalf("released grid caches %+v", s)
	}
}

// TestGridPurgeCacheKeepsCachingActive checks that PurgeCache drops cached
// chunks and rows immediately without disabling subsequent caching.
func TestGridPurgeCacheKeepsCachingActive(t *testing.T) {
	st := &wideStore{rows: 2, lines: 1}
	g := newGridIn([]Field{{Name: "a", Type: TypeString}}, st, newBudget[int, *chunk](1<<40), newBudget[int64, *renderedRow](1<<40))
	g.AddChunk([]int{1, 1})
	g.Finish(nil)

	if _, _, err := g.Cell(0, 0); err != nil {
		t.Fatal(err)
	}

	if s := g.CacheStats(); s.ChunkEntries == 0 || s.RowEntries == 0 {
		t.Fatalf("before PurgeCache: %+v, want non-empty", s)
	}

	g.PurgeCache()

	if s := g.CacheStats(); s != (CacheStats{}) {
		t.Fatalf("after PurgeCache: %+v, want empty", s)
	}

	if _, _, err := g.Cell(0, 0); err != nil {
		t.Fatal(err)
	}

	if s := g.CacheStats(); s.ChunkEntries == 0 || s.RowEntries == 0 {
		t.Fatalf("after re-read following PurgeCache: %+v, want caching active", s)
	}
}

// failingStore fails every load.
type failingStore struct{ loads int }

var errFailingStore = errors.New("failing store")

func (f *failingStore) Load(int) ([][]any, error) {
	f.loads++

	return nil, errFailingStore
}

// TestGridCountsFailedChunkLoads checks that a failed load counts, so a
// store's decode count never exceeds ChunkLoads.
func TestGridCountsFailedChunkLoads(t *testing.T) {
	st := &failingStore{}
	g := newGridIn([]Field{{Name: "a", Type: TypeString}}, st, newBudget[int, *chunk](1<<40), newBudget[int64, *renderedRow](1<<40))
	g.AddChunk([]int{1, 1})
	g.Finish(nil)

	for range 2 {
		if _, err := g.Row(0); !errors.Is(err, errFailingStore) {
			t.Fatalf("Row(0) = %v, want %v", err, errFailingStore)
		}
	}

	if _, _, err := g.Cell(1, 0); !errors.Is(err, errFailingStore) {
		t.Fatalf("Cell(1, 0) = %v, want %v", err, errFailingStore)
	}

	if got := g.ChunkLoads(); got != 3 || st.loads != 3 {
		t.Fatalf("ChunkLoads %d, store loads %d, want 3", got, st.loads)
	}

	if s := g.CacheStats(); s.ChunkEntries != 0 {
		t.Fatalf("failed loads cached: %+v", s)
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

func TestRowCacheChargesRetainedPayload(t *testing.T) {
	const size = 1 << 20
	fields := []Field{{Name: "text", Type: TypeString}, {Name: "data", Type: TypeBytes}}
	store := &MemoryStore{}
	grid := NewGrid(fields, store)
	defer grid.Release()
	AppendRows(grid, store, [][]any{{strings.Repeat("x", size), make([]byte, size)}})
	grid.Finish(nil)
	if _, _, err := grid.Cell(0, 0); err != nil {
		t.Fatal(err)
	}
	if got := grid.CacheStats().RowBytes; got < 2*size {
		t.Errorf("retained %d payload bytes, charged %d", 2*size, got)
	}
}

func TestRowCacheEvicts45x4MiBPayloads(t *testing.T) {
	const chunks = 45
	const size = 4 << 20
	fields := []Field{{Name: "s", Type: TypeString}}
	spill, err := NewSpillStore(t.TempDir(), func(raw []byte) ([][]any, error) {
		return [][]any{{string(raw)}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer spill.Close()

	g := NewGrid(fields, spill)
	defer g.Release()

	for i := range chunks {
		blob := bytes.Repeat([]byte{byte('A' + i%26)}, size)
		blob[0] = byte(i)
		if err := AppendSpilled(g, spill, blob); err != nil {
			t.Fatal(err)
		}
	}
	g.Finish(nil)

	for i := range chunks {
		if _, _, err := g.Cell(int64(i), 0); err != nil {
			t.Fatal(err)
		}
	}

	st := g.CacheStats()
	if st.RowBytes > rowCacheBytes || st.ChunkBytes > chunkCacheBytes {
		t.Fatalf("cache stats exceeded budget: %+v", st)
	}
}
