package chartdata

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
)

// genStore generates the rows of a grid on Load (no memory per row) and
// counts the rows it generates.
type genStore struct {
	chunk int
	gen   func(row int64) []any
	made  atomic.Int64
}

func (s *genStore) Load(ci int) ([][]any, error) {
	rows := make([][]any, s.chunk)
	for i := range rows {
		rows[i] = s.gen(int64(ci*s.chunk + i))
	}

	s.made.Add(int64(len(rows)))

	return rows, nil
}

// genGrid is a grid of n generated rows of fields in chunks of chunk
// rows (n a multiple of chunk, or the last chunk is short).
type genGrid struct {
	*results.Grid

	store *genStore
}

func newGenGrid(fields []results.Field, chunk int, gen func(int64) []any) genGrid {
	st := &genStore{chunk: chunk, gen: gen}

	return genGrid{results.NewGrid(fields, st), st}
}

// add registers n more rows, in whole chunks.
func (g genGrid) add(n int) {
	ones := make([]int, g.store.chunk)
	for i := range ones {
		ones[i] = 1
	}

	for ; n > 0; n -= g.store.chunk {
		g.AddChunk(ones[:min(n, g.store.chunk)])
	}
}

func fields(specs ...string) []results.Field {
	fs := make([]results.Field, len(specs))
	for i, s := range specs {
		name, typ, _ := strings.Cut(s, ":")
		fs[i] = results.Field{Name: name, Type: typ}
	}

	return fs
}

// privateBudget is a chart budget of MaxChartBytes of a test's own.
func privateBudget() *memBudget { return &memBudget{max: MaxChartBytes} }

func resolved(t *testing.T, p Picks, g *results.Grid) Resolved {
	t.Helper()

	r := Resolve(&p, g.Columns())
	if r.NoChart != "" {
		t.Fatal(r.NoChart)
	}

	return r
}

func extend(t *testing.T, tb *Table) {
	t.Helper()

	if err := tb.Extend(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestTableCap(t *testing.T) {
	capOf := func(ys int) int64 {
		g, p := wideGrid(0, ys)

		return newTableIn(privateBudget(), g.Grid, resolved(t, p, g.Grid)).Cap()
	}

	for ys := 1; ys <= MaxY; ys++ {
		want := min(MaxRows, MaxChartBytes/(12+9*int64(ys)+16*int64(min(ys, MaxSeries))))
		if got := capOf(ys); got != want {
			t.Errorf("|Y| = %d: Cap = %d, want %d", ys, got, want)
		}
	}

	if c := capOf(4); c != 1_048_576 {
		t.Fatalf("|Y| = 4: Cap = %d", c)
	}

	if c := capOf(5); c != 979_691 {
		t.Fatalf("|Y| = 5: Cap = %d, want the first below MaxRows", c)
	}

	// A resolution that does not fit the grid's columns reads nothing.
	g := results.NewGrid(nil, &results.MemoryStore{})
	if c := newTableIn(privateBudget(), g, Resolved{X: 0, Y: []int{1}, Breakdown: -1}).Cap(); c != 0 {
		t.Fatalf("columns out of range: Cap = %d", c)
	}
}

func numberGrid(n int) genGrid {
	g := newGenGrid(fields("x:INT64", "y:FLOAT64"), 8192, func(i int64) []any { return []any{i, float64(i % 7)} })
	g.add(n)

	return g
}

func TestTableReadsAtMostMaxRows(t *testing.T) {
	for _, n := range []int{MaxRows, MaxRows + 1} {
		g := numberGrid(n)
		tb := newTableIn(privateBudget(), g.Grid, resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid))
		extend(t, tb)

		if tb.Rows() != MaxRows || tb.memCut {
			t.Fatalf("%d rows loaded: read %d (memory cut %v), want %d", n, tb.Rows(), tb.memCut, MaxRows)
		}

		if v, _ := tb.yv[0].at(10); tb.xs[MaxRows-1] != MaxRows-1 || v.f != 3 {
			t.Fatal("values read wrong")
		}

		tb.Release()
	}
}

func TestTableExtendReadsOnlyNewRows(t *testing.T) {
	g := numberGrid(10_000)
	tb := newTableIn(privateBudget(), g.Grid, resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid))

	extend(t, tb)

	made := g.store.made.Load()
	if tb.Rows() != 10_000 || made > 2*8192 {
		t.Fatalf("first Extend: %d rows, generated %d", tb.Rows(), made)
	}

	extend(t, tb) // nothing new

	if g.store.made.Load() != made {
		t.Fatal("an Extend without new rows read the grid")
	}

	g.add(3 * 8192)
	extend(t, tb)

	// Chunk 1 holds rows 8192..9999 and was read whole: only the three
	// new chunks are loaded.
	if tb.Rows() != 10_000+3*8192 || g.store.made.Load()-made != 3*8192 {
		t.Fatalf("second Extend: %d rows, generated %d more", tb.Rows(), g.store.made.Load()-made)
	}

	// The store numbers rows by chunk: the last row is chunk 4's last.
	if tb.xs[10_000] != 2*8192 || tb.xs[len(tb.xs)-1] != 5*8192-1 {
		t.Fatal("rows out of order")
	}
}

func categoryGrid(n, distinct int) genGrid {
	g := newGenGrid(fields("c:STRING", "y:INT64", "b:STRING"), 4096, func(i int64) []any {
		return []any{fmt.Sprintf("c%05d", i%int64(distinct)), i, fmt.Sprintf("b%05d", i%int64(distinct))}
	})
	g.add(n)

	return g
}

func countCode(codes []int32, c int32) int {
	n := 0

	for _, v := range codes {
		if v == c {
			n++
		}
	}

	return n
}

func TestTableCategoryAndBreakdownCaps(t *testing.T) {
	for _, distinct := range []int{MaxCategories, MaxCategories + 1} {
		g := categoryGrid(2*(MaxCategories+1), distinct)
		tb := newTableIn(privateBudget(), g.Grid, resolved(t, Picks{Kind: Bar, X: "c", Y: []string{"y"}, Breakdown: "b"}, g.Grid))
		extend(t, tb)

		over := distinct - MaxCategories // distinct values past the cap
		wantRows := 2 * over             // each value appears twice

		if got := countCode(tb.xg, codeOver); got != wantRows || len(tb.xDict.labels) != MaxCategories {
			t.Errorf("%d categories: %d rows over the cap, %d labels; want %d", distinct, got, len(tb.xDict.labels), wantRows)
		}

		if got := countCode(tb.bk, codeOver); got != wantRows || len(tb.bDict.labels) != MaxBreakdown {
			t.Errorf("%d breakdown values: %d rows over the cap; want %d", distinct, got, wantRows)
		}

		tb.Release()
	}
}

func TestTableNullCodes(t *testing.T) {
	g := newGenGrid(fields("c:STRING", "y:STRING", "b:STRING"), 16, func(i int64) []any {
		if i%2 == 0 {
			return []any{nil, nil, nil}
		}

		return []any{"a", "v", "k"}
	})
	g.add(16)

	tb := newTableIn(privateBudget(), g.Grid, resolved(t, Picks{Kind: Bar, X: "c", Y: []string{"y"}, Breakdown: "b", Agg: Count}, g.Grid))
	extend(t, tb)

	_, null := tb.yv[0].at(0)
	if v, ok := tb.yv[0].at(1); tb.xg[0] != codeNull || tb.xg[1] != 0 || null || !ok || v.f != 1 {
		t.Fatalf("xg %v ys %v %v", tb.xg[:2], v, ok)
	}

	if tb.bDict.labels[tb.bk[0]] != "NULL" || tb.bDict.labels[tb.bk[1]] != "k" {
		t.Fatalf("breakdown labels %v", tb.bDict.labels)
	}
}

func TestLabelClip(t *testing.T) {
	exact := strings.Repeat("a", MaxLabelBytes)
	if got := label(results.TypeString, exact); got != exact {
		t.Fatalf("%d-byte label cut to %d bytes", len(exact), len(got))
	}

	// A 3-byte rune at bytes 1023..1025: the cut goes before it.
	long := strings.Repeat("a", MaxLabelBytes-1) + "€" + "b"
	got := label(results.TypeString, long)

	if want := strings.Repeat("a", MaxLabelBytes-1) + "…"; got != want || !utf8.ValidString(got) {
		t.Fatalf("label = %d bytes %q…, want %d bytes", len(got), got[len(got)-8:], len(want))
	}

	if got := label(results.TypeInt64, int64(42)); got != "42" {
		t.Fatalf("INT64 label %q", got)
	}

	if got := label(results.TypeTimestamp, time.Unix(0, 0)); got != "1970-01-01 00:00:00 UTC" {
		t.Fatalf("TIMESTAMP label %q", got)
	}
}

func TestTableKeysOnTheFullValue(t *testing.T) {
	prefix := strings.Repeat("a", MaxLabelBytes)

	// Values that differ after their first 1 KiB stay apart; the second
	// label gets " (2)" since both read the same.
	g := memGrid(fields("c:STRING", "y:FLOAT64"), [][]any{{prefix + "X", 1.0}, {prefix + "Y", 2.0}, {prefix + "X", 4.0}})

	c := build(t, g, Picks{Kind: Bar, X: "c", Y: []string{"y"}})
	if want := []string{prefix + "…", prefix + "… (2)"}; !reflect.DeepEqual(labels(c), want) || !sameFloats(values(c, 0), []float64{5, 2}) {
		t.Fatalf("long labels: %d groups %v", len(c.Groups), values(c, 0))
	}

	// Control: values that differ inside the first 1 KiB, no suffix.
	short := prefix[:10]
	g = memGrid(fields("c:STRING", "y:FLOAT64"), [][]any{{short + "X" + prefix, 1.0}, {short + "Y" + prefix, 2.0}})

	if c := build(t, g, Picks{Kind: Bar, X: "c", Y: []string{"y"}}); len(c.Groups) != 2 || strings.HasSuffix(c.Groups[1].Label, ")") {
		t.Fatalf("control: %v", labels(c))
	}

	// A NULL breakdown and the STRING "NULL" are two series.
	g = memGrid(fields("c:STRING", "b:STRING", "y:FLOAT64"), [][]any{{"a", nil, 1.0}, {"a", "NULL", 2.0}})
	if got := names(build(t, g, Picks{Kind: Bar, X: "c", Y: []string{"y"}, Breakdown: "b"})); !reflect.DeepEqual(got, []string{"NULL (2)", "NULL"}) {
		t.Fatalf("NULL and \"NULL\": %v", got)
	}

	// Non-STRING values key on their full text, not the grid's 500-rune cell.
	long := strings.Repeat("[1,", 400)
	g = memGrid(fields("c:JSON", "y:FLOAT64"), [][]any{{long + "1]", 1.0}, {long + "2]", 2.0}})

	if c := build(t, g, Picks{Kind: Bar, X: "c", Y: []string{"y"}}); len(c.Groups) != 2 {
		t.Fatalf("JSON values merged: %v", labels(c))
	}
}

func TestTableMatches(t *testing.T) {
	g := numberGrid(10)
	r := resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid)
	tb := newTableIn(privateBudget(), g.Grid, r)

	bar := resolved(t, Picks{Kind: Bar, X: "x", Y: []string{"y"}, Agg: Avg}, g.Grid)
	if !tb.Matches(g.Grid, r) || !tb.Matches(g.Grid, bar) {
		t.Fatal("same columns do not match")
	}

	other := numberGrid(10)
	if tb.Matches(other.Grid, r) || tb.Matches(g.Grid, resolved(t, Picks{X: "y", Y: []string{"x"}}, g.Grid)) {
		t.Fatal("another grid or other columns match")
	}
}

// wideGrid has a DATE-free number X and ys FLOAT64 Y columns.
func wideGrid(n, ys int) (genGrid, Picks) {
	specs := []string{"x:INT64"}
	p := Picks{X: "x"}

	for j := range ys {
		specs = append(specs, fmt.Sprintf("y%02d:FLOAT64", j))
		p.Y = append(p.Y, fmt.Sprintf("y%02d", j))
	}

	row := make([]any, ys+1)
	g := newGenGrid(fields(specs...), 4096, func(i int64) []any {
		r := make([]any, len(row))
		r[0] = i

		for j := 1; j < len(r); j++ {
			r[j] = float64(j)
		}

		return r
	})
	g.add(n)

	return g, p
}

func TestTableSharesTheBudget(t *testing.T) {
	const rows = 20_000

	cost := rowCost(1)
	b := &memBudget{max: rows*cost + rows*cost/2} // 1.5 tables

	ga, p := wideGrid(rows, 1)
	gb, _ := wideGrid(rows, 1)
	a := newTableIn(b, ga.Grid, resolved(t, p, ga.Grid))
	c := newTableIn(b, gb.Grid, resolved(t, p, gb.Grid))

	extend(t, a)
	extend(t, c)

	if a.Rows() != rows || a.memCut || a.Bytes() != rows*cost {
		t.Fatalf("first table: %d rows, cut %v, %d bytes", a.Rows(), a.memCut, a.Bytes())
	}

	if c.Rows() != rows/2 || !c.memCut || b.inUse() != b.max {
		t.Fatalf("second table: %d rows, cut %v; budget %d of %d", c.Rows(), c.memCut, b.inUse(), b.max)
	}

	// Releasing the first gives the second its room on the next Extend.
	a.Release()
	extend(t, c)

	if c.Rows() != rows || c.memCut || b.inUse() != rows*cost {
		t.Fatalf("after release: %d rows, cut %v, budget %d", c.Rows(), c.memCut, b.inUse())
	}

	c.Release()

	if b.inUse() != 0 {
		t.Fatalf("budget holds %d after both released", b.inUse())
	}

	// A released table reads nothing more.
	c.Release()
	gb.add(4096)

	if err := c.Extend(t.Context()); !errors.Is(err, ErrReleased) || c.Rows() != 0 || b.inUse() != 0 {
		t.Fatalf("released table: %v, %d rows, budget %d", err, c.Rows(), b.inUse())
	}
}

func TestTableBudgetControlJustUnder(t *testing.T) {
	const rows = 20_000

	b := &memBudget{max: 2 * rows * rowCost(1)} // exactly two tables

	ga, p := wideGrid(rows, 1)
	gb, _ := wideGrid(rows, 1)
	a := newTableIn(b, ga.Grid, resolved(t, p, ga.Grid))
	c := newTableIn(b, gb.Grid, resolved(t, p, gb.Grid))

	extend(t, a)
	extend(t, c)

	if a.Rows() != rows || c.Rows() != rows || a.memCut || c.memCut {
		t.Fatalf("tables read %d and %d rows (cut %v %v), want all", a.Rows(), c.Rows(), a.memCut, c.memCut)
	}
}

func TestTableLabelsCountInTheBudget(t *testing.T) {
	g := categoryGrid(100, 100)
	r := resolved(t, Picks{Kind: Bar, X: "c", Y: []string{"y"}}, g.Grid)

	// Room for the rows' block but not every label: the table stops at
	// the first label it cannot reserve.
	b := &memBudget{max: reserveRows*rowCost(1) + 10*(6+labelOverhead)}
	tb := newTableIn(b, g.Grid, r)
	extend(t, tb)

	if tb.Rows() != 10 || !tb.memCut || len(tb.xDict.labels) != 10 {
		t.Fatalf("read %d rows, %d labels, cut %v", tb.Rows(), len(tb.xDict.labels), tb.memCut)
	}

	if want := 10*rowCost(1) + 10*(6+labelOverhead); tb.Bytes() != want || b.inUse() != want {
		t.Fatalf("holds %d bytes (budget %d), want %d after the trim", tb.Bytes(), b.inUse(), want)
	}
}

// TestTableRealBudget crosses MaxChartBytes itself: two tables of 32 Y
// columns (460 bytes a row) share the process budget.
func TestTableRealBudget(t *testing.T) {
	if used := chartMemory.inUse(); used != 0 {
		t.Fatalf("chart memory in use before the test: %d", used)
	}

	cost := rowCost(MaxY)
	under := MaxChartBytes / cost / 2 // two tables of this many rows fit

	run := func(rows int64) (a, b *Table) {
		ga, p := wideGrid(int(rows), MaxY)
		gb, _ := wideGrid(int(rows), MaxY)
		a = NewTable(ga.Grid, resolved(t, p, ga.Grid))
		b = NewTable(gb.Grid, resolved(t, p, gb.Grid))
		extend(t, a)
		extend(t, b)

		return a, b
	}

	a, b := run(under)
	if a.Rows() != under || b.Rows() != under || a.memCut || b.memCut {
		t.Fatalf("control: %d and %d of %d rows read", a.Rows(), b.Rows(), under)
	}

	a.Release()
	b.Release()

	a, b = run(under + 1000)
	if a.Rows() != under+1000 || a.memCut {
		t.Fatalf("first table: %d rows, cut %v", a.Rows(), a.memCut)
	}

	if want := (MaxChartBytes - (under+1000)*cost) / cost; b.Rows() != want || !b.memCut {
		t.Fatalf("second table: %d rows (cut %v), want %d", b.Rows(), b.memCut, want)
	}

	a.Release()
	b.Release()

	if used := chartMemory.inUse(); used != 0 {
		t.Fatalf("chart memory in use after release: %d", used)
	}
}

func TestTableCleanupReturnsMemory(t *testing.T) {
	b := privateBudget()

	func() {
		g := numberGrid(1000)
		tb := newTableIn(b, g.Grid, resolved(t, Picks{X: "x", Y: []string{"y"}}, g.Grid))
		extend(t, tb)

		if b.inUse() == 0 {
			t.Fatal("nothing reserved")
		}
	}()

	for range 50 {
		runtime.GC()

		if b.inUse() == 0 {
			return
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatalf("a table dropped without Release still holds %d bytes", b.inUse())
}
