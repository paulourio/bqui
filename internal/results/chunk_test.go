package results

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// recStore serves chunks as Arrow records from gen, which returns a new
// reference per call, and as rows decoded from them.
type recStore struct {
	fields             []Field
	gen                func(ci int) arrow.RecordBatch
	rowLoads, recLoads atomic.Int64
}

func (s *recStore) Load(ci int) ([][]any, error) {
	s.rowLoads.Add(1)

	rec := s.gen(ci)
	defer rec.Release()

	return RowsFromRecord(s.fields, rec)
}

func (s *recStore) LoadRecord(ci int) (arrow.RecordBatch, error) {
	s.recLoads.Add(1)

	return s.gen(ci), nil
}

// heldRecords serves the same records on every load.
func heldRecords(recs []arrow.RecordBatch) func(int) arrow.RecordBatch {
	return func(ci int) arrow.RecordBatch {
		recs[ci].Retain()

		return recs[ci]
	}
}

// recordGrid registers chunks of st's records in a grid on the budgets.
func recordGrid(tb testing.TB, cb *budget[int, *chunk], rb *budget[int64, *renderedRow], st *recStore, chunks int) *Grid {
	tb.Helper()

	g := newGridIn(st.fields, st, cb, rb)

	for ci := range chunks {
		rec := st.gen(ci)
		counts, err := RecordLines(st.fields, rec)
		rec.Release()

		if err != nil {
			tb.Fatal(err)
		}

		g.AddChunk(counts)
	}

	g.Finish(nil)

	return g
}

// memoryGrid holds the decoded rows of st's chunks.
func memoryGrid(tb testing.TB, st *recStore, chunks int) *Grid {
	tb.Helper()

	m := &MemoryStore{}
	g := NewGrid(st.fields, m)

	for ci := range chunks {
		rows, err := st.Load(ci)
		if err != nil {
			tb.Fatal(err)
		}

		AppendRows(g, m, rows)
	}

	g.Finish(nil)

	return g
}

func bigBudgets() (*budget[int, *chunk], *budget[int64, *renderedRow]) {
	return newBudget[int, *chunk](1 << 40), newBudget[int64, *renderedRow](1 << 40)
}

// fixedFields and fixedRecord give records of a fixed shape: rows of
// about strLen bytes, with arrays, NULL structs and NUMERIC values.
var fixedFields = []Field{
	{Name: "id", Type: TypeInt64},
	{Name: "s", Type: TypeString},
	{Name: "tags", Type: TypeString, Repeated: true},
	{Name: "st", Type: TypeStruct, Fields: []Field{{Name: "n", Type: TypeNumeric}}},
}

func fixedRecord(tb testing.TB, mem memory.Allocator, start, n, strLen int) arrow.RecordBatch {
	tb.Helper()

	sc := arrow.NewSchema([]arrow.Field{
		{Name: "id", Type: arrow.PrimitiveTypes.Int64},
		{Name: "s", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "tags", Type: arrow.ListOf(arrow.BinaryTypes.String)},
		{Name: "st", Type: arrow.StructOf(arrow.Field{Name: "n", Type: &arrow.Decimal128Type{Precision: 38, Scale: 9}, Nullable: true}), Nullable: true},
	}, nil)

	bld := array.NewRecordBuilder(mem, sc)
	defer bld.Release()

	ids := as[*array.Int64Builder](tb, bld.Field(0))
	ss := as[*array.StringBuilder](tb, bld.Field(1))
	tags := as[*array.ListBuilder](tb, bld.Field(2))
	tag := as[*array.StringBuilder](tb, tags.ValueBuilder())
	st := as[*array.StructBuilder](tb, bld.Field(3))
	num := as[*array.Decimal128Builder](tb, st.FieldBuilder(0))
	pad := strings.Repeat("x", strLen)

	for id := start; id < start+n; id++ {
		ids.Append(int64(id))
		ss.Append(pad[:max(strLen-len(strconv.Itoa(id)), 0)] + strconv.Itoa(id))
		tags.Append(true)

		for k := range id % 3 {
			tag.Append("t" + strconv.Itoa(k))
		}

		if id%5 == 0 {
			st.AppendNull()
			num.AppendNull()
		} else {
			st.Append(true)
			num.Append(decimal128.FromI64(int64(id) * 10_000_000))
		}
	}

	return bld.NewRecordBatch()
}

func fixedStore(tb testing.TB, mem memory.Allocator, rows, strLen int) *recStore {
	return &recStore{fields: fixedFields, gen: func(ci int) arrow.RecordBatch {
		return fixedRecord(tb, mem, ci*rows, rows, strLen)
	}}
}

// checkSameGrid compares every row and every line of a record-chunk grid
// with a grid of the decoded rows.
func checkSameGrid(t *testing.T, got, want *Grid) {
	t.Helper()

	rows, lines, _ := want.Size()
	if r, l, _ := got.Size(); r != rows || l != lines {
		t.Fatalf("size %d rows %d lines, want %d, %d", r, l, rows, lines)
	}

	for r := range rows {
		a, aerr := got.Row(r)
		b, berr := want.Row(r)

		if aerr != nil || berr != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("row %d: %#v (%v), want %#v (%v)", r, a, aerr, b, berr)
		}
	}

	var ca, cb []Cell

	for line := range lines {
		var aerr, berr error

		var pa, pb Pos

		ca, pa, aerr = got.LineCells(line, ca)
		cb, pb, berr = want.LineCells(line, cb)

		if aerr != nil || berr != nil || pa != pb || !reflect.DeepEqual(ca, cb) {
			t.Fatalf("line %d: %v %+v (%v), want %v %+v (%v)", line, ca, pa, aerr, cb, pb, berr)
		}
	}
}

// TestRecordChunkRowsMatchDecoded reads every row and line of grids over
// record chunks: random nested schemas (sliced records too) and three
// 10k-row batches, against grids of the decoded rows.
func TestRecordChunkRowsMatchDecoded(t *testing.T) {
	gen := &lineGen{rng: rand.New(rand.NewPCG(7, 9)), tb: t}

	for s := range 12 {
		fields := make([]Field, 1+gen.rng.IntN(4))
		for i := range fields {
			fields[i] = gen.field(fmt.Sprintf("f%d_%d", s, i), 0)
		}

		recs := make([]arrow.RecordBatch, 3)
		for i := range recs {
			rec := gen.record(fields, 30+gen.rng.IntN(60))
			if i == 1 {
				sliced := rec.NewSlice(3, rec.NumRows()-2)
				rec.Release()
				rec = sliced
			}

			recs[i] = rec
		}

		st := &recStore{fields: fields, gen: heldRecords(recs)}
		cb, rb := bigBudgets()
		checkSameGrid(t, recordGrid(t, cb, rb, st, len(recs)), memoryGrid(t, st, len(recs)))

		if st.recLoads.Load() == 0 {
			t.Fatal("the grid never loaded a record")
		}

		for _, r := range recs {
			r.Release()
		}
	}

	st := fixedStore(t, memory.DefaultAllocator, 10_000, 64)
	cb, rb := bigBudgets()
	g := recordGrid(t, cb, rb, st, 3)
	loads := st.rowLoads.Load()

	checkSameGrid(t, g, memoryGrid(t, st, 3))

	if n := st.rowLoads.Load() - loads; n != 3 { // the memory grid's loads only
		t.Errorf("%d row decodes, want 3 (the record grid decodes none)", n)
	}

	if n := g.ChunkLoads(); n != 3 || st.recLoads.Load() != 3 {
		t.Errorf("ChunkLoads %d, record loads %d; want 3 of each", n, st.recLoads.Load())
	}
}

func TestRecordChunkBlockSize(t *testing.T) {
	for _, c := range []struct {
		bytes int64
		rows  int
		want  int
	}{
		{0, 0, 1},
		{1, 100, maxBlockRows},
		{1, 10, 10},
		{1024 * 100, 100, 64},  // 64 rows of 1 KiB: the byte bound
		{1025 * 100, 100, 63},  // just over it
		{(1 << 20) * 3, 3, 1},  // 1 MiB rows: one per block
		{(1 << 30) * 2, 2, 1},  // larger than a block: still one
		{blockBytes / 2, 1, 1}, // one row
	} {
		if got := blockRows(c.bytes, c.rows); got != c.want {
			t.Errorf("blockRows(%d, %d) = %d, want %d", c.bytes, c.rows, got, c.want)
		}
	}

	for _, c := range []struct{ strLen, want int }{{1 << 20, 1}, {1000, 62}, {900, maxBlockRows}, {10, maxBlockRows}} {
		rec := fixedRecord(t, memory.DefaultAllocator, 0, 64, c.strLen)

		ch, err := newRecordChunk(fixedFields, rec)
		if err != nil {
			t.Fatal(err)
		}

		if ch.block != c.want {
			t.Errorf("%d-byte rows (%d record bytes): block %d, want %d", c.strLen, recordBytes(rec), ch.block, c.want)
		}

		ch.release()
	}
}

// TestRecordChunkCostTracksBlocks checks the cache cost of a record chunk
// as its blocks are built, and that growing blocks evict across grids.
func TestRecordChunkCostTracksBlocks(t *testing.T) {
	const rows = 1000

	st := fixedStore(t, memory.DefaultAllocator, rows, 100)
	cb, rb := bigBudgets()
	g := recordGrid(t, cb, rb, st, 2)

	rec := st.gen(0)
	ref, err := newRecordChunk(fixedFields, rec)
	if err != nil {
		t.Fatal(err)
	}

	defer ref.release()

	base := ref.cost
	_, grew0 := ref.row(0)
	_, grew1 := ref.row(ref.block)

	check := func(step string, want int64) {
		t.Helper()

		if got := g.CacheStats().ChunkBytes; got != want {
			t.Fatalf("%s: ChunkBytes %d, want %d", step, got, want)
		}
	}

	read := func(r int64) {
		t.Helper()

		if _, err := g.Row(r); err != nil {
			t.Fatal(err)
		}
	}

	read(0)
	check("first row", base+grew0)
	read(1)
	check("same block", base+grew0)
	read(int64(ref.block))
	check("second block", base+grew0+grew1)

	// Two grids on a budget of 4 chunks with one block each, plus half a
	// block: A holds 3 chunks, B one; B's growing chunk crosses the
	// budget and evicts A's least recently used chunk, never B's.
	warm := base + grew0
	small := newBudget[int, *chunk](4*warm + grew0/2)
	srb := newBudget[int64, *renderedRow](1 << 40)
	a := recordGrid(t, small, srb, fixedStore(t, memory.DefaultAllocator, rows, 100), 3)
	b := recordGrid(t, small, srb, fixedStore(t, memory.DefaultAllocator, rows, 100), 1)

	for ci := range int64(3) {
		if _, err := a.Row(ci * rows); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := b.Row(0); err != nil {
		t.Fatal(err)
	}

	if a.CacheStats().ChunkEntries != 3 || b.CacheStats().ChunkEntries != 1 {
		t.Fatalf("under the budget: A %+v, B %+v", a.CacheStats(), b.CacheStats())
	}

	for r := range int64(4 * ref.block) {
		if _, err := b.Row(r); err != nil {
			t.Fatal(err)
		}

		if tot := totals(small, srb); tot.ChunkBytes > small.max {
			t.Fatalf("row %d: %d B cached, budget %d", r, tot.ChunkBytes, small.max)
		}
	}

	if a.CacheStats().ChunkEntries != minChunkCache || b.CacheStats().ChunkEntries != 1 {
		t.Fatalf("over the budget: A %+v, B %+v", a.CacheStats(), b.CacheStats())
	}
}

// TestRecordChunksReleased checks with a checked allocator that cached
// records are freed by Release, and that a record another grid evicts
// stays allocated until its reader is done.
func TestRecordChunksReleased(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	st := fixedStore(t, mem, 500, 50)
	cb, rb := bigBudgets()
	g := recordGrid(t, cb, rb, st, 4)

	for r := int64(0); r < 2000; r += 500 { // one block per chunk: records stay
		if _, err := g.Row(r); err != nil {
			t.Fatal(err)
		}
	}

	if mem.CurrentAlloc() == 0 {
		t.Fatal("no record cached")
	}

	g.Release()
	mem.AssertSize(t, 0)

	// Reads after Release load, use and free their record.
	if _, err := g.Row(3); err != nil {
		t.Fatal(err)
	}

	mem.AssertSize(t, 0)

	// A reader's chunk is evicted by another grid's put.
	one, err := newRecordChunk(fixedFields, st.gen(0))
	if err != nil {
		t.Fatal(err)
	}

	one.row(0)
	small := newBudget[int, *chunk](3*one.cost + one.cost/2) // 3.5 chunks with one block
	one.release()

	a := recordGrid(t, small, rb, fixedStore(t, mem, 500, 50), 3)
	b := recordGrid(t, small, rb, fixedStore(t, mem, 500, 50), 2)

	for ci := range int64(3) {
		if _, err := a.Row(ci * 500); err != nil {
			t.Fatal(err)
		}
	}

	held, ok := a.chunkCache.acquire(0) // a reader's reference, A's LRU entry still

	if !ok {
		t.Fatal("chunk 0 not cached")
	}

	for ci := range int64(2) {
		if _, err := b.Row(ci * 500); err != nil {
			t.Fatal(err)
		}
	}

	if _, ok := a.chunkCache.peek(0); ok {
		t.Fatal("B's puts did not evict A's chunk 0")
	}

	a.Release()
	b.Release()

	if mem.CurrentAlloc() == 0 {
		t.Fatal("the evicted record was freed while its reader held it")
	}

	if row, _ := held.row(499); !reflect.DeepEqual(row[0], int64(499)) {
		t.Fatalf("held chunk row 499 = %#v", row)
	}

	held.release()
}

// TestRecordChunksConcurrentGrids reads two grids sharing a budget of
// about two records from two goroutines each (run with -race).
func TestRecordChunksConcurrentGrids(t *testing.T) {
	const rows, chunks = 300, 4

	probe := fixedRecord(t, memory.DefaultAllocator, 0, rows, 40)
	one, err := newRecordChunk(fixedFields, probe)
	if err != nil {
		t.Fatal(err)
	}

	cb := newBudget[int, *chunk](5 * one.cost / 2)
	rb := newBudget[int64, *renderedRow](1 << 16)
	one.release()

	stores := []*recStore{fixedStore(t, memory.DefaultAllocator, rows, 40), fixedStore(t, memory.DefaultAllocator, rows, 40)}
	grids := []*Grid{recordGrid(t, cb, rb, stores[0], chunks), recordGrid(t, cb, rb, stores[1], chunks)}
	want := memoryGrid(t, stores[0], chunks)

	var wg sync.WaitGroup

	// Scans read the same chunks while rows build blocks and drop records.
	for w := range 2 {
		g := grids[w]

		wg.Go(func() {
			for range 20 {
				for ci := range chunks {
					var r int64

					if _, err := g.scanChunkRows(t.Context(), ci, func(row []any) bool {
						exp, _ := want.Row(int64(ci*rows) + r)
						r++

						return reflect.DeepEqual(row, exp)
					}); err != nil || r != rows {
						t.Errorf("scan of chunk %d: %d rows, %v", ci, r, err)

						return
					}
				}
			}
		})
	}

	for w := range 4 {
		g := grids[w%2]

		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(w), 1))

			for range 2000 {
				r := rng.Int64N(rows * chunks)

				got, err := g.Row(r)
				if err != nil {
					t.Error(err)

					return
				}

				exp, _ := want.Row(r)
				if !reflect.DeepEqual(got, exp) {
					t.Errorf("row %d: %#v, want %#v", r, got, exp)

					return
				}

				if _, _, err := g.Cell(rng.Int64N(rows*chunks), 1); err != nil {
					t.Error(err)

					return
				}
			}
		})
	}

	wg.Wait()

	if tot := totals(cb, rb); tot.ChunkEntries > 2*minChunkCache {
		t.Errorf("%d chunks cached over a budget of about two", tot.ChunkEntries)
	}
}

// TestRecordChunkDropsRecord reads every row of record chunks: each chunk
// then frees its record and costs only its blocks, as decoded rows do.
func TestRecordChunkDropsRecord(t *testing.T) {
	const rows, chunks = 500, 3

	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	st := fixedStore(t, mem, rows, 50)
	cb, rb := bigBudgets()
	g := recordGrid(t, cb, rb, st, chunks)

	defer g.Release()

	var want int64

	for ci := range chunks {
		ref, err := newRecordChunk(fixedFields, st.gen(ci))
		if err != nil {
			t.Fatal(err)
		}

		for r := range rows {
			ref.row(r)
		}

		want += ref.cost
		ref.release()
	}

	for r := range int64(rows * chunks) {
		if _, err := g.Row(r); err != nil {
			t.Fatal(err)
		}
	}

	if n := mem.CurrentAlloc(); n != 0 {
		t.Errorf("fully read chunks still hold %d record bytes", n)
	}

	if st := g.CacheStats(); st.ChunkEntries != chunks || st.ChunkBytes != want {
		t.Errorf("cache %+v, want %d entries of %d B in all (blocks only)", st, chunks, want)
	}

	checkSameGrid(t, g, memoryGrid(t, st, chunks))

	if n := g.ChunkLoads(); n != chunks {
		t.Errorf("%d chunk loads, want %d: a dropped record must not be reloaded", n, chunks)
	}
}

// TestRecordChunkDropWaitsForScans completes a chunk while a scan reads
// its record: the drop leaves the record to the scan, which frees it when
// it ends.
func TestRecordChunkDropWaitsForScans(t *testing.T) {
	const rows = 500

	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	st := fixedStore(t, mem, rows, 50)
	cb, rb := bigBudgets()
	g := recordGrid(t, cb, rb, st, 1)

	defer g.Release()

	if _, err := g.Row(0); err != nil { // cached, one block built
		t.Fatal(err)
	}

	first, resume := make(chan struct{}), make(chan struct{})
	scanned := make(chan []any, rows)

	go func() {
		defer close(scanned)

		paused := false

		_, _ = g.scanChunkRows(context.Background(), 0, func(row []any) bool {
			if !paused {
				paused = true

				close(first)
				<-resume
			}

			scanned <- row

			return true
		})
	}()

	<-first

	for r := range int64(rows) { // every block: the chunk drops its record
		if _, err := g.Row(r); err != nil {
			t.Fatal(err)
		}
	}

	if mem.CurrentAlloc() == 0 {
		t.Fatal("the drop freed the record under a running scan")
	}

	close(resume)

	var r int64

	for row := range scanned {
		if want, _ := g.Row(r); !reflect.DeepEqual(row, want) {
			t.Fatalf("scanned row %d = %#v, want %#v", r, row, want)
		}

		r++
	}

	if r != rows {
		t.Fatalf("scanned %d rows", r)
	}

	if n := mem.CurrentAlloc(); n != 0 {
		t.Errorf("%d record bytes left after the scan", n)
	}
}
