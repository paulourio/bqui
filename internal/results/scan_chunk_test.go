package results

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// ipcBlob encodes rec as an Arrow IPC stream, as Storage batches are kept.
func ipcBlob(tb testing.TB, rec arrow.RecordBatch) []byte {
	tb.Helper()

	var buf bytes.Buffer

	w := ipc.NewWriter(&buf, ipc.WithSchema(rec.Schema()))
	if err := w.Write(rec); err != nil {
		tb.Fatal(err)
	}

	if err := w.Close(); err != nil {
		tb.Fatal(err)
	}

	return buf.Bytes()
}

var errNoBatch = errors.New("ipc stream without a batch")

func ipcRecord(data []byte) (arrow.RecordBatch, error) {
	r, err := ipc.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Release()

	if !r.Next() {
		return nil, errors.Join(errNoBatch, r.Err())
	}

	rec := r.RecordBatch()
	rec.Retain()

	return rec, nil
}

// recordSpill spills chunks fixed records of rows rows as IPC blobs into a
// store that serves records, as Storage results do.
func recordSpill(t *testing.T, cb *budget[int, *chunk], chunks, rows int) *Grid {
	t.Helper()

	decodeRows := func(data []byte) ([][]any, error) {
		rec, err := ipcRecord(data)
		if err != nil {
			return nil, err
		}
		defer rec.Release()

		return RowsFromRecord(fixedFields, rec)
	}
	countLines := func(data []byte) ([]int, error) {
		rec, err := ipcRecord(data)
		if err != nil {
			return nil, err
		}
		defer rec.Release()

		return RecordLines(fixedFields, rec)
	}

	s, err := NewSpillStore(t.TempDir(), decodeRows, WithLineCounter(countLines), WithRecordDecoder(ipcRecord))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = s.Close() })

	g := newGridIn(fixedFields, s, cb, newBudget[int64, *renderedRow](1<<40))

	for ci := range chunks {
		rec := fixedRecord(t, memory.DefaultAllocator, ci*rows, rows, 40)
		blob := ipcBlob(t, rec)
		rec.Release()

		if err := AppendSpilled(g, s, blob); err != nil {
			t.Fatal(err)
		}
	}

	g.Finish(nil)

	return g
}

// restSpill spills chunks JSON blobs of rows rows (decoded rows only).
func restSpill(t *testing.T, chunks, rows int) *Grid {
	t.Helper()

	s, err := NewSpillStore(t.TempDir(), jsonDecode)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = s.Close() })

	g := NewGrid([]Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}, s)

	for ci := range chunks {
		if err := AppendSpilled(g, s, jsonBlob(t, ci*rows, rows)); err != nil {
			t.Fatal(err)
		}
	}

	g.Finish(nil)

	return g
}

// scanAll scans every chunk and checks each row against Row.
func scanAll(t *testing.T, g *Grid) {
	t.Helper()

	var next int64

	for ci := range len(g.chunks) {
		ok, err := g.scanChunkRows(t.Context(), ci, func(row []any) bool {
			want, err := g.Row(next)
			if err != nil || !reflect.DeepEqual(row, want) {
				t.Fatalf("row %d: scan %#v, Row %#v (%v)", next, row, want, err)
			}

			next++

			return true
		})
		if !ok || err != nil {
			t.Fatalf("chunk %d: %v %v", ci, ok, err)
		}
	}

	if rows, _, _ := g.Size(); next != rows {
		t.Fatalf("scanned %d of %d rows", next, rows)
	}
}

func TestScanChunkRowsMatchRow(t *testing.T) {
	scanAll(t, restSpill(t, 5, 100))

	cb := newBudget[int, *chunk](1 << 40)
	g := recordSpill(t, cb, 4, 300)

	// Chunk 1 cached with one block built, chunk 2 fully read (its record
	// dropped), the others not cached.
	if _, err := g.Row(310); err != nil {
		t.Fatal(err)
	}

	for r := int64(600); r < 900; r++ {
		if _, err := g.Row(r); err != nil {
			t.Fatal(err)
		}
	}

	scanAll(t, g)

	mg, _ := buildGrid(t, 3*ChunkRows)
	scanAll(t, mg)
}

// TestScanChunkRowsLeavesCacheAlone checks that a scan reads cached
// chunks without refreshing their recency or building their blocks, and
// loads uncached chunks without caching them.
func TestScanChunkRowsLeavesCacheAlone(t *testing.T) {
	cb := newBudget[int, *chunk](1 << 40)
	g := recordSpill(t, cb, 3, 300)

	for _, r := range []int64{0, 300} { // chunk 0 then 1: 0 is least recent
		if _, err := g.Row(r); err != nil {
			t.Fatal(err)
		}
	}

	back := func() int { return entry[int, *chunk](g.chunkCache.ll.Back()).k }
	st0, loads0 := g.CacheStats(), g.ChunkLoads()

	for _, ci := range []int{1, 2, 0} { // chunk 0 last: a refresh would move it to the front
		if _, err := g.scanChunkRows(t.Context(), ci, func([]any) bool { return true }); err != nil {
			t.Fatal(err)
		}
	}

	if st := g.CacheStats(); st != st0 {
		t.Errorf("cache %+v after scans, %+v before", st, st0)
	}

	if _, ok := g.chunkCache.peek(2); ok {
		t.Error("the scan cached chunk 2")
	}

	if b := back(); b != 0 {
		t.Errorf("least recent chunk %d after scans, want 0", b)
	}

	if n := g.ChunkLoads() - loads0; n != 1 {
		t.Errorf("%d loads for one uncached chunk", n)
	}
}

// blockingStore blocks LoadRecord until release is closed.
type blockingStore struct {
	*recStore

	entered, release chan struct{}
}

func (s *blockingStore) LoadRecord(ci int) (arrow.RecordBatch, error) {
	close(s.entered)
	<-s.release

	return s.recStore.LoadRecord(ci)
}

// TestScanChunkRowsUnlockedDecode checks that the grid's lock is free
// while a scan loads its chunk.
func TestScanChunkRowsUnlockedDecode(t *testing.T) {
	st := &blockingStore{recStore: fixedStore(t, memory.DefaultAllocator, 200, 20), entered: make(chan struct{}), release: make(chan struct{})}
	cb, rb := bigBudgets()
	g := newGridIn(fixedFields, st, cb, rb)

	rec := st.gen(0)
	counts, err := RecordLines(fixedFields, rec)
	rec.Release()

	if err != nil {
		t.Fatal(err)
	}

	g.AddChunk(counts)

	type result struct {
		rows int
		err  error
	}

	res := make(chan result, 1)

	go func() {
		var n int

		_, err := g.scanChunkRows(context.Background(), 0, func([]any) bool { n++; return true })
		res <- result{n, err}
	}()

	<-st.entered

	locked := make(chan struct{})

	go func() {
		g.Size()
		close(locked)
	}()

	select {
	case <-locked:
	case <-time.After(5 * time.Second):
		t.Error("the grid's lock is held while the scan loads its chunk")
	}

	close(st.release)

	if r := <-res; r.err != nil || r.rows != 200 {
		t.Fatalf("scan: %d rows, %v", r.rows, r.err)
	}
}

func TestScanChunkRowsStopsAndCancels(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	st := fixedStore(t, mem, 200, 20)
	cb, rb := bigBudgets()
	g := recordGrid(t, cb, rb, st, 2)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := g.scanChunkRows(ctx, 0, func([]any) bool { return true }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan: %v", err)
	}

	if g.ChunkLoads() != 0 {
		t.Fatal("a cancelled scan loaded its chunk")
	}

	var n int

	ok, err := g.scanChunkRows(t.Context(), 1, func([]any) bool { n++; return n < 3 })
	if ok || err != nil || n != 3 {
		t.Fatalf("stopped scan: ok %v, %v, %d rows", ok, err, n)
	}

	if _, err := g.scanChunkRows(t.Context(), 2, func([]any) bool { return true }); !errors.Is(err, ErrOutOfRange) {
		t.Fatalf("chunk 2 of 2: %v", err)
	}

	// The uncached scan freed its record (deferred AssertSize).
	if st := g.CacheStats(); st.ChunkEntries != 0 {
		t.Fatalf("scans cached %+v", st)
	}
}
