package chartdata

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/maphash"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/results"
)

// nullX is a NULL number or time X: a NaN of its own, apart from the NaN
// of a value that is not a number (NaN, unparsable text).
var nullX = math.Float64frombits(0x7ffc_0000_0000_4e55)

func isNullX(x float64) bool { return math.Float64bits(x) == math.Float64bits(nullX) }

// Codes of category X and breakdown values that are not dictionary
// labels.
const (
	codeNull int32 = -1 // NULL X: left out and counted
	codeOver int32 = -2 // a new value past the dictionary's cap
)

// Memory estimates, in bytes.
const (
	// labelOverhead is a dictionary label beyond its text: its string
	// header in the label list and its entries in the key and display
	// maps.
	labelOverhead = 96
	// reserveRows is how many rows Extend reserves at a time.
	reserveRows = 4096
)

// dict numbers distinct values in first-seen order, at most max. It is
// keyed on the full value, so two values never share a code, and keeps
// only the label shown for each (see label); two values whose labels
// read the same get " (2)", " (3)"… appended to the later ones.
type dict struct {
	idx    map[string]int32 // valueKey → code
	shown  map[string]int   // label → values shown with it
	null   int32            // NULL's code, codeNull before the first NULL
	labels []string
	max    int
	seed   maphash.Seed
}

func newDict(limit int) dict {
	return dict{idx: make(map[string]int32), shown: make(map[string]int), null: codeNull, max: limit, seed: maphash.MakeSeed()}
}

// valueKey identifies a value's full text without keeping all of it: the
// text itself up to MaxLabelBytes, else its first MaxLabelBytes bytes,
// its length and a 64-bit hash of all of it (prefix, length and hash
// must all agree for two long values to share a key).
func (d *dict) valueKey(full string) string {
	if len(full) <= MaxLabelBytes {
		return full
	}

	var tail [17]byte

	binary.LittleEndian.PutUint64(tail[1:], maphash.String(d.seed, full))
	binary.LittleEndian.PutUint64(tail[9:], uint64(len(full)))

	return full[:MaxLabelBytes] + string(tail[:])
}

// Table holds the rows of one grid reduced to what a chart reads: X,
// breakdown and Y values of the resolved columns, at most Cap() rows.
// Its memory comes from the process-wide chart budget (MaxChartBytes):
// rows are reserved before they are read, and when the budget is short
// the table reads fewer rows and the chart's note says so. Only the
// goroutine that builds may use it.
type Table struct {
	g      *results.Grid
	xi, bi int
	yi     []int
	xcol   results.Column
	bcol   results.Column
	ycols  []results.Column
	xNum   bool   // X goes on a number or time axis: xs, else xg
	yNum   []bool // Y is a number: its value, else 1 for non-NULL (Count)

	n  int64       // rows read
	xs []float64   // number/time X; nullX for NULL
	xg []int32     // category X: label code, codeNull or codeOver
	bk []int32     // breakdown label code or codeOver; nil without breakdown
	ys [][]float64 // per Y column; NaN for NULL

	xDict, bDict dict

	limit   int64 // Cap()
	rowCost int64 // bytes reserved per row (table and the chart's points)
	granted int64 // rows reserved
	memCut  bool  // the shared budget refused rows or labels
	mem     *hold

	released atomic.Bool // set by Release from any goroutine
}

// ErrReleased is what Extend and Build return for a released table.
var ErrReleased = errors.New("chartdata: the table was released")

// rowCost is the memory one row may take: 8 bytes of X, 4 of breakdown,
// 8 per Y value and, for a line chart, a 16-byte point for each drawn
// series it feeds (at most one per Y, MaxSeries in all).
func rowCost(ys int) int64 { return int64(12 + 8*ys + 16*min(ys, MaxSeries)) }

// NewTable starts an empty table for r's columns of g. Its Cap is
// min(MaxRows, MaxChartBytes / rowCost) with rowCost = 12 + 8·|Y| +
// 16·min(|Y|, MaxSeries) bytes, Y counting every present Y column. A
// table for a resolution without a chart reads nothing. Release it when
// it is no longer used (a table dropped without Release returns its
// memory when it is collected).
func NewTable(g *results.Grid, r Resolved) *Table {
	return newTableIn(chartMemory, g, r)
}

func newTableIn(b *memBudget, g *results.Grid, r Resolved) *Table {
	t := &Table{g: g, xi: r.X, bi: r.Breakdown, yi: slices.Clone(r.Y), rowCost: rowCost(len(r.Y)), mem: b.newHold()}
	t.limit = min(MaxRows, MaxChartBytes/t.rowCost)
	runtime.AddCleanup(t, (*hold).drop, t.mem)

	if g == nil || !fits(r, len(g.Columns())) {
		t.limit = 0

		return t
	}

	cols := g.Columns()
	t.xcol = cols[t.xi]
	_, err := chart.ColumnAxis(t.xcol.Type)
	t.xNum = err == nil

	if !t.xNum {
		t.xDict = newDict(MaxCategories)
	}

	if t.bi >= 0 {
		t.bcol, t.bDict = cols[t.bi], newDict(MaxBreakdown)
	}

	for _, i := range t.yi {
		t.ycols = append(t.ycols, cols[i])
		t.yNum = append(t.yNum, numberType(cols[i].Type))
	}

	t.ys = make([][]float64, len(t.yi))

	return t
}

// fits reports whether r charts something with columns in [0, n).
func fits(r Resolved, n int) bool {
	ok := r.X >= 0 && r.X < n && r.Breakdown < n && len(r.Y) > 0

	for _, i := range r.Y {
		ok = ok && i >= 0 && i < n
	}

	return ok
}

// Matches reports whether t reads the same grid and columns as r would.
func (t *Table) Matches(g *results.Grid, r Resolved) bool {
	return t.g == g && t.xi == r.X && t.bi == r.Breakdown && slices.Equal(t.yi, r.Y)
}

// Rows is the number of rows read.
func (t *Table) Rows() int64 { return t.n }

// Cap is the most rows the table reads.
func (t *Table) Cap() int64 { return t.limit }

// Bytes is the chart memory the table holds, estimated: its rows at
// rowCost each and its labels.
func (t *Table) Bytes() int64 { return t.mem.reserved() }

// Release returns the table's memory to the chart budget once no chart
// built from it holds it either. It is idempotent and safe from any
// goroutine, also while the worker extends or builds: it only marks the
// table, and the worker frees the rows at its next Extend or Build,
// which then return ErrReleased (an Extend in progress stops at the
// next row). Drop the table after releasing it.
func (t *Table) Release() {
	t.released.Store(true)
	t.mem.drop()
}

// freeIfReleased frees a released table's rows on the worker and
// reports whether it was released.
func (t *Table) freeIfReleased() bool {
	if !t.released.Load() {
		return false
	}

	t.xs, t.xg, t.bk, t.ys = nil, nil, nil, nil
	t.xDict, t.bDict = dict{}, dict{}
	t.n, t.limit, t.granted = 0, 0, 0

	return true
}

// Extend reads rows t.Rows()..min(loaded, Cap) from the grid with
// ScanRows, reserving their memory first; when the chart budget is
// short it stops early (a later Extend tries again). Proportional to
// the new rows: off the main thread. A grid error (results.ErrClosed
// after the run closed) is returned; the rows read before it stay.
func (t *Table) Extend(ctx context.Context) error {
	if t.freeIfReleased() {
		return ErrReleased
	}

	if t.limit == 0 {
		return nil
	}

	loaded, _, _ := t.g.Size()

	to := min(loaded, t.limit)
	if t.n >= to {
		return nil
	}

	t.memCut = false
	defer t.trim()

	_, err := t.g.ScanRows(ctx, t.n, to, t.add)
	if t.freeIfReleased() {
		return ErrReleased
	}

	return err
}

// trim returns rows reserved but not read to the budget.
func (t *Table) trim() {
	t.mem.shrink((t.granted - t.n) * t.rowCost)
	t.granted = t.n
}

// add appends one grid row; false stops the scan (out of chart memory).
func (t *Table) add(row []any) bool {
	if t.n == t.granted {
		got := t.mem.grow(t.rowCost, min(reserveRows, t.limit-t.n))
		if got == 0 {
			t.memCut = !t.released.Load()

			return false
		}

		t.granted += got
	}

	var xv float64

	xc, bc := codeNull, codeNull

	x, _ := results.LeafValue(row, t.xcol)
	if t.xNum {
		xv = nullX
		if x != nil {
			xv = chart.ColumnValue(t.xcol.Type, x)
		}
	} else if x != nil {
		if xc = t.code(&t.xDict, t.xcol.Type, x); xc == codeMem {
			return false
		}
	}

	if t.bi >= 0 {
		b, _ := results.LeafValue(row, t.bcol)
		if bc = t.code(&t.bDict, t.bcol.Type, b); bc == codeMem {
			return false
		}
	}

	t.appendRow(row, xv, xc, bc)

	return true
}

func (t *Table) appendRow(row []any, xv float64, xc, bc int32) {
	if t.xNum {
		t.xs = append(t.xs, xv)
	} else {
		t.xg = append(t.xg, xc)
	}

	if t.bi >= 0 {
		t.bk = append(t.bk, bc)
	}

	for j, c := range t.ycols {
		v, _ := results.LeafValue(row, c)

		switch {
		case t.yNum[j]:
			t.ys[j] = append(t.ys[j], chart.ColumnValue(c.Type, v))
		case v == nil:
			t.ys[j] = append(t.ys[j], math.NaN())
		default:
			t.ys[j] = append(t.ys[j], 1)
		}
	}

	t.n++
}

// codeMem is code's answer when a new label finds no chart memory.
const codeMem int32 = -3

// code is v's code in d (NULL has its own, labelled "NULL"), adding a
// new value while d has room and its memory can be reserved.
func (t *Table) code(d *dict, typ string, v any) int32 {
	var key string

	if v == nil {
		if d.null != codeNull {
			return d.null
		}
	} else {
		key = d.valueKey(fullText(typ, v))
		if c, ok := d.idx[key]; ok {
			return c
		}
	}

	if len(d.labels) >= d.max {
		return codeOver
	}

	shown := "NULL"
	if v != nil {
		shown = label(typ, v)
	}

	if n := d.shown[shown]; n > 0 {
		shown += " (" + strconv.Itoa(n+1) + ")"
	}

	cost := int64(len(shown)) + labelOverhead
	if key != shown {
		cost += int64(len(key))
	}

	if t.mem.grow(cost, 1) == 0 {
		t.memCut = !t.released.Load()

		return codeMem
	}

	c := int32(len(d.labels))    //nolint:gosec // below d.max, at most MaxBreakdown
	shown = strings.Clone(shown) // do not keep the row's memory

	if v == nil {
		d.null = c
	} else {
		d.idx[strings.Clone(key)] = c
	}

	d.shown[label(typ, v)]++
	d.labels = append(d.labels, shown)

	return c
}

// fullText is a value's whole text, the dictionary's key: a STRING as it
// is, another type as the grid's value inspector shows it.
func fullText(typ string, v any) string {
	if s, ok := v.(string); ok && typ == results.TypeString {
		return s
	}

	return results.FormatValue(typ, v)
}

// label is a category or breakdown value as a chart shows it: a STRING
// as it is, another type as a grid cell shows it, cut on a rune boundary
// to at most MaxLabelBytes bytes plus "…". NULL is "NULL".
func label(typ string, v any) string {
	if v == nil {
		return "NULL"
	}

	s, ok := v.(string)
	if !ok || typ != results.TypeString {
		s = results.FormatCell(typ, v)
	}

	return clipBytes(s, MaxLabelBytes)
}

// clipBytes is s cut before the first rune that ends past byte n, with
// "…" appended when it was cut.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}

	cut := 0

	for i := range s {
		if i > n {
			break
		}

		cut = i
	}

	return s[:cut] + "…"
}
