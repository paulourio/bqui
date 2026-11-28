package results

import (
	"math/rand/v2"
	"os"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// chunkCost is the cache cost of one chunk of wideGrid(_, rows, lines).
func chunkCost(t *testing.T, rows, lines int) int64 {
	t.Helper()

	g, _ := wideGridIn(newBudget[int, [][]any](1<<40), newBudget[int64, *renderedRow](1<<40), 1, rows, lines)
	if _, err := g.Row(0); err != nil {
		t.Fatal(err)
	}

	return g.CacheStats().ChunkBytes
}

// Shape of the wide grids in the budget tests.
const budgetRows, budgetLines = 64, 2

// readChunks reads the first row of each chunk in cis through Row, which
// uses the chunk cache only.
func readChunks(t *testing.T, g *Grid, cis ...int) {
	t.Helper()

	for _, ci := range cis {
		if _, err := g.Row(int64(ci * budgetRows)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSharedBudgetAcrossGrids(t *testing.T) {
	cost := chunkCost(t, budgetRows, budgetLines)
	cb := newBudget[int, [][]any](cost * 11 / 2) // 5.5 chunks
	rb := newBudget[int64, *renderedRow](rowCacheBytes)

	a, sa := wideGridIn(cb, rb, 8, budgetRows, budgetLines)
	b, sb := wideGridIn(cb, rb, 8, budgetRows, budgetLines)

	readChunks(t, a, 0, 1, 2, 3, 4, 5)

	if st := a.CacheStats(); st.ChunkEntries != 5 {
		t.Fatalf("alone, A caches %d chunks, want 5 (the budget)", st.ChunkEntries)
	}

	readChunks(t, b, 0, 1, 2, 3)

	tot := totals(cb, rb)
	if tot.ChunkBytes > cb.max {
		t.Fatalf("grids hold %d B together, budget %d", tot.ChunkBytes, cb.max)
	}

	if st := a.CacheStats(); st.ChunkEntries != minChunkCache {
		t.Fatalf("A keeps %d chunks, want its floor %d", st.ChunkEntries, minChunkCache)
	}

	if st := b.CacheStats(); st.ChunkEntries != 3 {
		t.Fatalf("B keeps %d chunks, want 3", st.ChunkEntries)
	}

	// B keeps its newest chunks; A keeps its last two.
	loadsA, loadsB := sa.loads, sb.loads
	readChunks(t, b, 1, 2, 3)
	readChunks(t, a, 4, 5)

	if sa.loads != loadsA || sb.loads != loadsB {
		t.Fatalf("cached chunks reloaded: A %d, B %d", sa.loads-loadsA, sb.loads-loadsB)
	}

	// A misses a chunk: the least recently used entry overall is B's
	// chunk 1, not A's own, so B gives it up.
	readChunks(t, a, 0)

	if st := b.CacheStats(); st.ChunkEntries != 2 {
		t.Fatalf("B keeps %d chunks after A's miss, want 2", st.ChunkEntries)
	}

	loadsB = sb.loads
	readChunks(t, b, 2, 3)

	if sb.loads != loadsB {
		t.Fatal("B lost one of its newest chunks")
	}

	readChunks(t, b, 1)

	if sb.loads != loadsB+1 {
		t.Fatal("B's least recently used chunk was not the one evicted")
	}

	if tot := totals(cb, rb); tot.ChunkBytes > cb.max {
		t.Fatalf("grids hold %d B together, budget %d", tot.ChunkBytes, cb.max)
	}
}

func TestBudgetKeepsEachGridFloor(t *testing.T) {
	cb := newBudget[int, [][]any](1) // smaller than any entry
	rb := newBudget[int64, *renderedRow](1)

	a, _ := wideGridIn(cb, rb, 8, budgetRows, budgetLines)
	b, _ := wideGridIn(cb, rb, 8, budgetRows, budgetLines)

	readChunks(t, a, 0, 1)

	for _, line := range []int64{0, budgetLines} { // two rows: the floor
		if _, _, err := a.Cell(line, 0); err != nil {
			t.Fatal(err)
		}
	}

	for ci := range 8 {
		readChunks(t, b, ci)

		if _, _, err := b.Cell(int64(ci*budgetRows*budgetLines), 0); err != nil {
			t.Fatal(err)
		}
	}

	for name, g := range map[string]*Grid{"A": a, "B": b} {
		if st := g.CacheStats(); st.ChunkEntries != minChunkCache || st.RowEntries != minRowCache {
			t.Errorf("%s: %d chunks, %d rows; want the floors %d, %d",
				name, st.ChunkEntries, st.RowEntries, minChunkCache, minRowCache)
		}
	}
}

func TestReleaseDropsGridCaches(t *testing.T) {
	cb := newBudget[int, [][]any](chunkCacheBytes)
	rb := newBudget[int64, *renderedRow](rowCacheBytes)

	a, sa := wideGridIn(cb, rb, 4, budgetRows, budgetLines)
	b, _ := wideGridIn(cb, rb, 4, budgetRows, budgetLines)

	var want []Cell

	for _, g := range []*Grid{a, b} {
		for line := range int64(4 * budgetRows * budgetLines) {
			c, _, err := g.Cell(line, 1)
			if err != nil {
				t.Fatal(err)
			}

			if g == a {
				want = append(want, c)
			}
		}
	}

	before, stA := totals(cb, rb), a.CacheStats()
	if stA.ChunkEntries == 0 || stA.RowEntries == 0 {
		t.Fatalf("A cached nothing: %+v", stA)
	}

	a.Release()
	a.Release() // idempotent

	if st := a.CacheStats(); st != (CacheStats{}) {
		t.Fatalf("released grid still caches %+v", st)
	}

	after := totals(cb, rb)
	if after.ChunkBytes != before.ChunkBytes-stA.ChunkBytes || after.RowBytes != before.RowBytes-stA.RowBytes {
		t.Fatalf("totals %+v -> %+v, A held %+v", before, after, stA)
	}

	// Still correct, uncached, after release.
	loads := sa.loads

	for line := range int64(4 * budgetRows * budgetLines) {
		c, _, err := a.Cell(line, 1)
		if err != nil {
			t.Fatal(err)
		}

		if c != want[line] {
			t.Fatalf("line %d after release: %+v, want %+v", line, c, want[line])
		}
	}

	if sa.loads == loads {
		t.Fatal("reads after release never loaded: something still caches")
	}

	if st := a.CacheStats(); st != (CacheStats{}) {
		t.Fatalf("released grid cached again: %+v", st)
	}

	if st := b.CacheStats(); st.ChunkEntries == 0 {
		t.Fatal("releasing A dropped B's caches")
	}
}

// checkBudget fails unless b's cost is non-negative and equals the sum of
// its registered accounts.
func checkBudget[K comparable, V any](t *testing.T, name string, b *budget[K, V]) {
	t.Helper()

	b.mu.Lock()
	defer b.mu.Unlock()

	var sum int64
	for acct := range b.shards {
		sum += acct.cost
	}

	if b.cost < 0 || b.cost != sum {
		t.Errorf("%s budget: cost %d, accounts sum %d", name, b.cost, sum)
	}
}

// TestCleanupBeforeReleaseKeepsBudget forces the order Release used to
// allow when it was a grid's last use: the GC cleanup drops the grid's
// accounts first, then Release (or a put) runs on the same shards. The
// budget must still return to exactly zero.
func TestCleanupBeforeReleaseKeepsBudget(t *testing.T) {
	cb := newBudget[int, [][]any](chunkCacheBytes)
	rb := newBudget[int64, *renderedRow](rowCacheBytes)

	g, _ := wideGridIn(cb, rb, 4, budgetRows, budgetLines)
	for line := range int64(4 * budgetRows * budgetLines) {
		if _, _, err := g.Cell(line, 0); err != nil {
			t.Fatal(err)
		}
	}

	accts := gridAccts{chunkB: cb, chunks: g.chunkCache.acct, rowB: rb, rows: g.rowCache.acct}
	accts.drop()

	// A put after the drop must not count either.
	g.chunkCache.put(99, nil, 1<<20)
	g.Release()

	checkBudget(t, "chunk", cb)
	checkBudget(t, "row", rb)

	if st := totals(cb, rb); st != (CacheStats{}) {
		t.Errorf("budgets hold %+v after drop and release, want zero", st)
	}
}

func TestUnreachableGridLeavesBudget(t *testing.T) {
	cb := newBudget[int, [][]any](chunkCacheBytes)
	rb := newBudget[int64, *renderedRow](rowCacheBytes)

	func() {
		g, _ := wideGridIn(cb, rb, 4, 64, 2)
		for line := range int64(4 * 64 * 2) {
			if _, _, err := g.Cell(line, 0); err != nil {
				t.Fatal(err)
			}
		}

		if st := totals(cb, rb); st.ChunkBytes == 0 || st.RowBytes == 0 {
			t.Fatalf("nothing cached: %+v", st)
		}
	}()

	var st CacheStats

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		runtime.GC()

		if st = totals(cb, rb); st == (CacheStats{}) {
			return
		}
	}

	t.Fatalf("an unreachable grid still holds %+v of the budgets", st)
}

// TestSharedBudgetConcurrentGrids reads and ingests two grids sharing
// small budgets from several goroutines, so evictions cross grids all the
// time. With no race detector (CGO_ENABLED=0), run it with -count 50; a
// deadlock dumps every goroutine.
func TestSharedBudgetConcurrentGrids(t *testing.T) {
	const lines = 3

	cost := chunkCost(t, 32, lines)
	cb := newBudget[int, [][]any](cost * 5)
	rb := newBudget[int64, *renderedRow](64 << 10)

	type shape struct {
		g    *Grid
		rows int
	}

	var grids []shape

	for _, rows := range []int{32, 48} {
		g, _ := wideGridIn(cb, rb, 2, rows, lines)
		grids = append(grids, shape{g, rows})
	}

	var wg sync.WaitGroup

	errs := make(chan string, 64)

	for i, s := range grids {
		counts := make([]int, s.rows)
		for j := range counts {
			counts[j] = lines
		}

		wg.Go(func() { // ingest
			for range 14 {
				s.g.AddChunk(counts)
				runtime.Gosched()
			}

			s.g.Finish(nil)
		})

		for r := range 3 {
			wg.Go(func() { // readers
				rng := rand.New(rand.NewPCG(uint64(i), uint64(r)))

				for n := range 250 {
					if i == 1 && r == 0 && n == 120 {
						s.g.Release() // concurrent with reads
					}

					total, _, _ := s.g.Size()
					row := rng.Int64N(total)

					v, err := s.g.Row(row)
					if err != nil {
						errs <- err.Error()

						return
					}

					want := strings.Repeat("x", 48) + strconv.Itoa(int(row)/s.rows)
					if v[1] != want {
						errs <- "row " + strconv.FormatInt(row, 10) + " has another chunk's values"

						return
					}

					if _, _, err := s.g.LineCells(row*lines, nil); err != nil {
						errs <- err.Error()

						return
					}

					_ = s.g.CacheStats()
					_ = totals(cb, rb)
				}
			})
		}
	}

	done := make(chan struct{})

	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 2)

		t.Fatal("deadlock: readers and ingest did not finish")
	}

	close(errs)

	for e := range errs {
		t.Error(e)
	}

	// At rest, each budget's total is exactly what the grids cache, and
	// stays within the budget unless every grid is at its floor.
	checkBudget(t, "chunk", cb)
	checkBudget(t, "row", rb)

	var sum CacheStats

	for _, s := range grids {
		st := s.g.CacheStats()
		sum.ChunkBytes += st.ChunkBytes
		sum.ChunkEntries += st.ChunkEntries
		sum.RowBytes += st.RowBytes
		sum.RowEntries += st.RowEntries
	}

	tot := totals(cb, rb)
	if tot != sum {
		t.Errorf("budgets hold %+v, the grids cache %+v", tot, sum)
	}

	if tot.ChunkBytes > cb.max && tot.ChunkEntries > len(grids)*minChunkCache {
		t.Errorf("grids hold %+v, chunk budget %d", tot, cb.max)
	}

	runtime.KeepAlive(grids)
}
