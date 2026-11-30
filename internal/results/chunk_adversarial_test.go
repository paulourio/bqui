package results

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// poisonAlloc tracks live allocations, poisons freed memory (so a read
// after free sees garbage instead of the old values), and records double
// frees and frees of unknown memory.
type poisonAlloc struct {
	mu        sync.Mutex
	live      map[uintptr]int
	bad       []string
	allocs    atomic.Int64
	liveBytes atomic.Int64
}

func newPoisonAlloc() *poisonAlloc { return &poisonAlloc{live: map[uintptr]int{}} }

func (p *poisonAlloc) Allocate(size int) []byte {
	if size == 0 {
		return []byte{}
	}

	raw := make([]byte, size+64)
	off := 0
	if r := uintptr(unsafe.Pointer(&raw[0])) % 64; r != 0 {
		off = int(64 - r)
	}

	b := raw[off : off+size : off+size]

	p.mu.Lock()
	p.live[uintptr(unsafe.Pointer(&b[0]))] = size
	p.mu.Unlock()
	p.allocs.Add(1)
	p.liveBytes.Add(int64(size))

	return b
}

func (p *poisonAlloc) Reallocate(size int, b []byte) []byte {
	nb := p.Allocate(size)
	copy(nb, b)
	p.Free(b)

	return nb
}

func (p *poisonAlloc) Free(b []byte) {
	if cap(b) == 0 {
		return
	}

	b = b[:cap(b)]
	k := uintptr(unsafe.Pointer(&b[0]))

	p.mu.Lock()
	size, ok := p.live[k]
	if !ok {
		p.bad = append(p.bad, fmt.Sprintf("free of unknown or freed block %#x (len %d)", k, len(b)))
	} else {
		delete(p.live, k)
	}
	p.mu.Unlock()

	if ok {
		p.liveBytes.Add(-int64(size))

		for i := range b[:size] {
			b[i] = 0xA5
		}
	}
}

func (p *poisonAlloc) check(t *testing.T) {
	t.Helper()

	p.mu.Lock()
	defer p.mu.Unlock()

	for _, s := range p.bad {
		t.Error(s)
	}
}

// TestRecordChunkAdversarial interleaves Row, Cell, LineCells, scans
// of cached and uncached chunks, full reads (record drops), and Release of
// grids still being read, across grids on a budget of about two records,
// with an allocator that poisons freed memory.
func TestRecordChunkAdversarial(t *testing.T) {
	const rows, chunks, slots = 200, 6, 3

	mem := newPoisonAlloc()

	want := memoryGrid(t, fixedStore(t, memory.DefaultAllocator, rows, 40), chunks)

	probe := fixedRecord(t, memory.DefaultAllocator, 0, rows, 40)
	one, err := newRecordChunk(fixedFields, probe)
	if err != nil {
		t.Fatal(err)
	}

	cb := newBudget[int, *chunk](5 * one.cost / 2)
	rb := newBudget[int64, *renderedRow](4 << 10) // tiny: renders miss and re-read chunks
	one.release()

	var grids [slots]atomic.Pointer[Grid]

	var all sync.Mutex

	var made []*Grid

	newGrid := func() *Grid {
		g := recordGrid(t, cb, rb, fixedStore(t, mem, rows, 40), chunks)

		all.Lock()
		made = append(made, g)
		all.Unlock()

		return g
	}

	for i := range grids {
		grids[i].Store(newGrid())
	}

	deadline := time.Now().Add(1500 * time.Millisecond)
	ctx := context.Background()

	var wg sync.WaitGroup

	var fails atomic.Int64

	fail := func(format string, a ...any) {
		if fails.Add(1) <= 5 {
			t.Errorf(format, a...)
		}
	}

	// Random reads.
	for w := range 4 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(w), 11))

			var cells []Cell

			for time.Now().Before(deadline) && fails.Load() == 0 {
				g := grids[rng.IntN(slots)].Load()
				r := rng.Int64N(rows * chunks)

				got, err := g.Row(r)
				exp, _ := want.Row(r)

				if err != nil || !reflect.DeepEqual(got, exp) {
					fail("row %d: %#v (%v), want %#v", r, got, err, exp)

					return
				}

				_, lines, _ := g.Size()
				line := rng.Int64N(lines)

				c, _, err := g.LineCells(line, cells)
				cw, _, _ := want.LineCells(line, nil)

				if err != nil || !reflect.DeepEqual(c, cw) {
					fail("line %d: %v (%v), want %v", line, c, err, cw)

					return
				}

				cells = c
			}
		})
	}

	// Full sequential reads of one chunk: build every block, drop the record.
	for w := range 2 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(w), 13))

			for time.Now().Before(deadline) && fails.Load() == 0 {
				g := grids[rng.IntN(slots)].Load()
				ci := rng.IntN(chunks)

				for r := int64(ci * rows); r < int64((ci+1)*rows); r++ {
					got, err := g.Row(r)
					exp, _ := want.Row(r)

					if err != nil || !reflect.DeepEqual(got, exp) {
						fail("full read row %d: %#v (%v), want %#v", r, got, err, exp)

						return
					}
				}
			}
		})
	}

	// Scans of cached and uncached chunks.
	for w := range 3 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(w), 17))

			for time.Now().Before(deadline) && fails.Load() == 0 {
				g := grids[rng.IntN(slots)].Load()
				ci := rng.IntN(chunks)
				r := int64(ci * rows)
				stop := int64(rows)

				if rng.IntN(4) == 0 {
					stop = rng.Int64N(rows) + 1 // stop early sometimes
				}

				var n int64

				_, err := g.scanChunkRows(ctx, ci, func(row []any) bool {
					exp, _ := want.Row(r + n)
					if !reflect.DeepEqual(row, exp) {
						fail("scan chunk %d row %d: %#v, want %#v", ci, n, row, exp)

						return false
					}

					n++

					if n%37 == 0 {
						runtime.Gosched()
					}

					return n < stop
				})
				if err != nil || n != stop {
					fail("scan chunk %d: %d rows of %d, %v", ci, n, stop, err)

					return
				}
			}
		})
	}

	// Release grids while they are read, and replace them.
	wg.Go(func() {
		rng := rand.New(rand.NewPCG(5, 19))

		for time.Now().Before(deadline) && fails.Load() == 0 {
			time.Sleep(time.Duration(rng.IntN(3000)) * time.Microsecond)

			i := rng.IntN(slots)
			old := grids[i].Swap(newGrid())

			old.Release()

			if rng.IntN(2) == 0 {
				old.Release() // idempotent
			}
		}
	})

	wg.Wait()

	all.Lock()
	for _, g := range made {
		g.Release()
	}
	all.Unlock()

	mem.check(t)

	if n := mem.liveBytes.Load(); n != 0 {
		t.Errorf("%d record bytes still allocated after every grid was released (%d grids)", n, len(made))
	}

	t.Logf("%d grids, %d allocations, budget %d B", len(made), mem.allocs.Load(), cb.max)
}

// TestRecordChunkAllTypes builds a record of every BigQuery type
// with many rows (several blocks), reads it through a record chunk in a
// shuffled order (so the record is dropped while blocks are read out of
// order), and compares with RowsFromRecord over a copy.
func TestRecordChunkAllTypes(t *testing.T) {
	mem := newPoisonAlloc()

	for _, n := range []int{1, 63, 64, 65, 1000} {
		rec := allTypesRecord(t, mem, n)
		ref := allTypesRecord(t, memory.DefaultAllocator, n)

		wantRows, err := RowsFromRecord(allTypesFields, ref)
		if err != nil {
			t.Fatal(err)
		}

		ref.Release()

		c, err := newRecordChunk(allTypesFields, rec)
		if err != nil {
			t.Fatal(err)
		}

		order := rand.New(rand.NewPCG(uint64(n), 1)).Perm(n)
		for _, i := range order {
			got, _ := c.row(i)
			if !reflect.DeepEqual(got, wantRows[i]) {
				t.Fatalf("n=%d row %d: %#v, want %#v", n, i, got, wantRows[i])
			}
		}

		if c.rec != nil && c.built == len(c.blocks) {
			t.Fatalf("n=%d: record kept after every block built", n)
		}

		// After the drop, a view yields built blocks equal to the rows.
		v := c.view()
		i := 0
		v.scan(func(row []any) bool {
			if !reflect.DeepEqual(row, wantRows[i]) {
				t.Fatalf("n=%d view row %d differs", n, i)
			}
			i++

			return true
		})
		v.done()

		if i != n {
			t.Fatalf("n=%d: view yielded %d rows", n, i)
		}

		c.release()

		// Read again from poisoned memory would differ: rows must be copies.
		for k := range n {
			got, _ := c.row(k)
			if !reflect.DeepEqual(got, wantRows[k]) {
				t.Fatalf("n=%d row %d after release differs: rows alias freed record memory", n, k)
			}
		}
	}

	mem.check(t)

	if b := mem.liveBytes.Load(); b != 0 {
		t.Errorf("%d bytes leaked", b)
	}
}

var _ arrow.RecordBatch // keep import if helpers move
