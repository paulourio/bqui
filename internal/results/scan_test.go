package results

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// scanStore generates rows {chunk*rows + i} on Load, counting loads, and
// blocks loads of chunk gate (when set) until release is closed.
type scanStore struct {
	rows int

	mu      sync.Mutex
	loads   int
	gate    int
	entered chan struct{}
	release chan struct{}
	fail    int // chunk whose Load fails (-1: none)
}

var errScanStore = errors.New("scan store failure")

func (s *scanStore) Load(ci int) ([][]any, error) {
	s.mu.Lock()
	s.loads++
	gated := s.release != nil && ci == s.gate
	s.mu.Unlock()

	if gated {
		close(s.entered)
		<-s.release
	}

	if ci == s.fail {
		return nil, errScanStore
	}

	out := make([][]any, s.rows)
	for i := range out {
		out[i] = []any{int64(ci*s.rows + i)}
	}

	return out, nil
}

// scanGrid is a grid of 4 chunks × 10 one-line rows of one INT64 column.
func scanGrid() (*Grid, *scanStore) {
	const chunks, rows = 4, 10

	st := &scanStore{rows: rows, fail: -1}
	g := newGridIn([]Field{{Name: "n", Type: TypeInt64}}, st,
		newBudget[int, [][]any](1<<40), newBudget[int64, *renderedRow](1<<40))

	counts := make([]int, rows)
	for i := range counts {
		counts[i] = 1
	}

	for range chunks {
		g.AddChunk(counts)
	}

	g.Finish(nil)

	return g, st
}

func scanned(t *testing.T, g *Grid, from, to int64) []int64 {
	t.Helper()

	var got []int64

	n, err := g.ScanRows(t.Context(), from, to, func(row []any) bool {
		got = append(got, row[0].(int64))

		return true
	})
	if err != nil {
		t.Fatal(err)
	}

	if n != int64(len(got)) {
		t.Fatalf("ScanRows returned %d, visited %d", n, len(got))
	}

	return got
}

func TestScanRowsVisitsRangeAcrossChunks(t *testing.T) {
	g, _ := scanGrid()

	got := scanned(t, g, 7, 33)
	if len(got) != 26 {
		t.Fatalf("visited %d rows, want 26", len(got))
	}

	for i, v := range got {
		if v != int64(7+i) {
			t.Fatalf("row %d = %d, want %d", i, v, 7+i)
		}
	}

	// Beyond the loaded rows: only what the grid holds.
	if got := scanned(t, g, 35, 1000); len(got) != 5 || got[4] != 39 {
		t.Fatalf("scan past the end = %v", got)
	}

	if got := scanned(t, g, 40, 50); len(got) != 0 {
		t.Fatalf("scan beyond the end = %v", got)
	}

	if got := scanned(t, g, -3, 2); len(got) != 2 || got[0] != 0 {
		t.Fatalf("negative from = %v", got)
	}
}

func TestScanRowsStopsWhenFnReturnsFalse(t *testing.T) {
	g, st := scanGrid()

	n, err := g.ScanRows(t.Context(), 0, 40, func(row []any) bool { return row[0].(int64) < 12 })
	if err != nil || n != 13 {
		t.Fatalf("visited %d (%v), want 13", n, err)
	}

	if st.loads != 2 {
		t.Fatalf("loaded %d chunks, want 2", st.loads)
	}
}

func TestScanRowsChecksContextBeforeEachChunk(t *testing.T) {
	g, st := scanGrid()
	ctx, cancel := context.WithCancel(t.Context())

	n, err := g.ScanRows(ctx, 5, 40, func([]any) bool {
		cancel()

		return true
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	if n != 5 || st.loads != 1 {
		t.Fatalf("visited %d rows over %d loads, want the rest of chunk 0 (5) and 1 load", n, st.loads)
	}
}

func TestScanRowsWrapsStoreErrors(t *testing.T) {
	g, st := scanGrid()
	st.fail = 2

	n, err := g.ScanRows(t.Context(), 0, 40, func([]any) bool { return true })
	if !errors.Is(err, errScanStore) || !strings.Contains(err.Error(), "chunk 2") {
		t.Fatalf("err = %v, want the store error naming chunk 2", err)
	}

	if n != 20 {
		t.Fatalf("visited %d, want the 20 rows before chunk 2", n)
	}
}

// frontChunk is the most recently used chunk in g's cache.
func frontChunk(g *Grid) int {
	g.chunkCache.lock()
	defer g.chunkCache.unlock()

	return entry[int, [][]any](g.chunkCache.ll.Front()).k
}

func TestScanRowsReadsRegisteredRows(t *testing.T) {
	g, st := scanGrid()
	g.AddChunk([]int{1, 1}) // chunk 4: the store has 10 rows, the grid 2

	if got := scanned(t, g, 38, 100); len(got) != 4 || got[3] != 41 {
		t.Fatalf("scan of a short chunk = %v, want rows 38..41", got)
	}

	st.rows = 1 // now the store returns fewer rows than registered

	_, err := g.ScanRows(t.Context(), 0, 10, func([]any) bool { return true })
	if !errors.Is(err, ErrOutOfRange) {
		t.Fatalf("store short of rows: err = %v", err)
	}
}

func TestScanRowsLeavesTheCacheAlone(t *testing.T) {
	g, st := scanGrid()

	for _, row := range []int64{0, 10} { // cache chunks 0, then 1
		if _, err := g.Row(row); err != nil {
			t.Fatal(err)
		}
	}

	before, loads := g.CacheStats(), st.loads

	// Chunk 0 is cached (read without a load), chunk 2 is not (loaded,
	// not cached). Chunk 1, the most recent, is not scanned.
	scanned(t, g, 0, 10)
	scanned(t, g, 20, 30)

	if st.loads != loads+1 {
		t.Fatalf("scan loaded %d chunks, want 1 (chunk 2 only)", st.loads-loads)
	}

	if after := g.CacheStats(); after != before {
		t.Fatalf("cache changed by a scan: %+v → %+v", before, after)
	}

	if f := frontChunk(g); f != 1 {
		t.Fatalf("most recent chunk after a scan = %d, want 1", f)
	}

	// Negative control: the same reads through Row change both.
	for _, row := range []int64{0, 20} {
		if _, err := g.Row(row); err != nil {
			t.Fatal(err)
		}
	}

	if after := g.CacheStats(); after == before {
		t.Fatal("control: reads through Row left the cache unchanged")
	}

	if f := frontChunk(g); f == 1 {
		t.Fatal("control: reads through Row left the recency unchanged")
	}
}

func TestScanRowsDoesNotBlockReadersDuringLoad(t *testing.T) {
	g, st := scanGrid()
	st.gate, st.entered, st.release = 2, make(chan struct{}), make(chan struct{})

	done := make(chan error, 1)

	go func() {
		_, err := g.ScanRows(context.Background(), 20, 30, func([]any) bool { return true })
		done <- err
	}()

	<-st.entered // the scan is inside Load of chunk 2

	read := make(chan error, 1)

	go func() {
		_, _, err := g.Cell(0, 0)
		read <- err
	}()

	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Cell blocked while a scan loaded a chunk")
	}

	close(st.release)

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestScanRowsOverResidentStore(t *testing.T) {
	g, _ := buildGrid(t, 3*ChunkRows+17)

	var ids []int64

	n, err := g.ScanRows(t.Context(), ChunkRows-1, ChunkRows+2, func(row []any) bool {
		ids = append(ids, row[0].(int64))

		return true
	})
	if err != nil || n != 3 || ids[0] != ChunkRows-1 || ids[2] != ChunkRows+1 {
		t.Fatalf("visited %d %v (%v)", n, ids, err)
	}

	if st := g.CacheStats(); st.ChunkEntries != 0 {
		t.Fatalf("resident chunks cached: %+v", st)
	}
}

func TestLeafValue(t *testing.T) {
	cols := Leaves(ordersFields())
	name, tier, qty := cols[1], cols[2], cols[4]

	row := order(7, "ana", nil, item("x", 1))

	cases := []struct {
		label string
		row   []any
		col   Column
		want  any
		ok    bool
	}{
		{"top level", row, cols[0], int64(7), true},
		{"through STRUCT", row, name, "ana", true},
		{"NULL leaf", row, tier, nil, true},
		{"NULL ancestor", []any{int64(1), nil, []any{}}, name, nil, true},
		{"repeated", row, qty, nil, false},
		{"path beyond the row", []any{int64(1)}, name, nil, false},
		{"STRUCT not a list", []any{int64(1), "oops", []any{}}, name, nil, false},
		{"empty path", row, Column{Name: "x"}, nil, false},
	}

	for _, c := range cases {
		v, ok := LeafValue(c.row, c.col)
		if v != c.want || ok != c.ok {
			t.Errorf("%s: LeafValue = %v, %v; want %v, %v", c.label, v, ok, c.want, c.ok)
		}
	}
}
