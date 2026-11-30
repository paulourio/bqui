package chartdata

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/maphash"
	"math"
	"runtime"
	"slices"
	"sort"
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

// Memory estimates, in bytes (64-bit).
const (
	// labelOverhead is a dictionary label beyond its text: its string
	// header in the label list and its entries in the key and display
	// maps.
	labelOverhead = 96
	sliceHeader   = 24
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
// each block of 4,096 rows is reserved before it is read, and only while
// the room a chart of those rows will need stays free too; when the
// budget is short the table reads fewer rows and the chart's note says
// so. Only the goroutine that builds may use it, except Release.
type Table struct {
	g      *results.Grid
	xi, bi int
	yi     []int
	xcol   results.Column
	bcol   results.Column
	ycols  []results.Column
	xNum   bool // X goes on a number or time axis: xs, else xg

	n  int64           // rows read
	xs blocks[float64] // number/time X; nullX for NULL
	xg blocks[int32]   // category X: label code, codeNull or codeOver
	bk blocks[int32]   // breakdown label code or codeOver; empty without breakdown
	yv []yvals         // per Y column

	xDict, bDict dict

	limit     int64 // Cap()
	blockCost int64 // heap of one block of rows
	memCut    bool  // the last Extend stopped: other holders had the budget
	selfCut   bool  // the last Extend stopped: the table alone fills the budget
	mem       *hold // the rows, the labels and roomHeld
	roomHeld  int64 // reserved for charting the rows read (see room)

	// The picks the room is reserved for: NewTable's, then the last
	// Build's.
	kind  Kind
	class XClass
	agg   Agg

	released atomic.Bool // set by Release from any goroutine
}

// ErrReleased is what Extend and Build return for a released table.
var ErrReleased = errors.New("chartdata: the table was released")

// NewTable starts an empty table for r's columns of g. Its Cap is
// MaxRows, or fewer when MaxChartBytes cannot hold that many rows and
// the room to chart them (see Table.Extend). A table for a resolution
// without a chart reads nothing. Release it when it is no longer used (a
// table dropped without Release returns its memory when collected).
func NewTable(g *results.Grid, r Resolved) *Table {
	return newTableIn(chartMemory, g, r)
}

func newTableIn(b *memBudget, g *results.Grid, r Resolved) *Table {
	t := &Table{g: g, xi: r.X, bi: r.Breakdown, yi: slices.Clone(r.Y), mem: b.newHold()}
	runtime.AddCleanup(t, (*hold).drop, t.mem)

	if g == nil || !fits(r, len(g.Columns())) {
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
		t.yv = append(t.yv, yvals{kind: kindOf(cols[i].Type)})
	}

	t.blockCost = t.costs()
	t.kind, t.class, t.agg = r.Picks.Kind, r.Class, r.Picks.Agg
	t.limit = t.capRows()

	return t
}

// plan makes r's picks the ones the table's room is reserved for (Build
// calls it): a later Extend reserves room for r's chart, and Cap follows.
func (t *Table) plan(r Resolved) {
	if t.kind != r.Picks.Kind || t.class != r.Class || t.agg != r.Picks.Agg {
		t.kind, t.class, t.agg = r.Picks.Kind, r.Class, r.Picks.Agg
		t.limit = t.capRows()
	}
}

// capRows is the most whole blocks of rows MaxChartBytes holds beside
// the room to chart them with the table's picks (see room), at most
// MaxRows.
func (t *Table) capRows() int64 {
	blocks := int64(sort.Search(MaxRows/blockRows, func(k int) bool {
		rows := int64(k+1) * blockRows

		return int64(k+1)*t.blockCost+t.room(rows) > MaxChartBytes
	}))

	return blocks * blockRows
}

// costs is the heap of one block of rows.
func (t *Table) costs() int64 {
	xb := int64(4)
	if t.xNum {
		xb = 8
	}

	block := blockRows*xb + sliceHeader

	if t.bi >= 0 {
		block += blockRows*4 + sliceHeader
	}

	for j := range t.yv {
		block += t.yv[j].blockBytes()
	}

	return block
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

// MemoryCut reports whether the last Extend stopped because the chart
// budget was short (other tables and charts held it).
func (t *Table) MemoryCut() bool { return t.memCut }

// CanChartMore reports whether a catch-up rebuild would chart more of t
// than c, the chart built from t and shown now (nil for none), does, and
// returns the channel to wait on when it would not. Counting c's memory
// as free (a catch-up releases c first), the budget has room for the
// table to read its next block of rows, or for c's picks to chart
// another block of the rows t holds.
//
// The channel is taken before the budget is read and is closed by the
// next return of chart memory to the budget, so a release that happens
// after the answer always wakes the waiter: there is no window to miss.
//
// The catch-up loop for a chart cut by memory (RowCount.MemoryCut), on
// the worker that owns t:
//
//	for shown.Rows.MemoryCut {
//		more, freed := t.CanChartMore(shown)
//		if !more {
//			<-freed // or the pane's stop signal
//			continue
//		}
//		shown.Release() // keep drawing its lines; hover pauses
//		t.Extend(ctx)
//		shown = swap(Build(ctx, t, r, o))
//	}
//
// Each catch-up charts at least one more block of rows unless another
// chart takes the room first, so the loop ends. O(1) apart from the
// budget's lock.
func (t *Table) CanChartMore(c *Chart) (bool, <-chan struct{}) {
	b := t.mem.b
	freed := b.freedChan()

	if t.released.Load() || t.limit == 0 {
		return false, freed
	}

	free := b.available()
	if c != nil && c.mem != nil {
		free += c.mem.reserved()
	}

	if loaded, _, _ := t.g.Size(); t.memCut && t.n < min(loaded, t.limit) &&
		free >= t.blockCost+max(t.room(t.n+blockRows)-t.roomHeld, 0) {
		return true, freed
	}

	if c == nil || c.Rows.Charted >= t.n {
		return false, freed
	}

	next := min(c.Rows.Charted+blockRows, t.n)

	return free+t.roomHeld >= t.need(next, t.groupsFor(next), c.Kind, c.X.Class, c.agg), freed
}

// Row accessors (i < t.n).
func (t *Table) xAt(i int) float64 { return t.xs.at(i) }
func (t *Table) xgAt(i int) int32  { return t.xg.at(i) }

func (t *Table) bkAt(i int) int32 {
	if t.bi < 0 {
		return 0
	}

	return t.bk.at(i)
}

// Cap is the most rows the table reads.
func (t *Table) Cap() int64 { return t.limit }

// Bytes is the chart memory the table holds: its blocks of rows and its
// labels.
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

	t.xs, t.xg, t.bk, t.yv = nil, nil, nil, nil
	t.xDict, t.bDict = dict{}, dict{}
	t.n, t.limit, t.roomHeld = 0, 0, 0

	return true
}

// Extend reads rows t.Rows()..min(loaded, Cap) from the grid with
// ScanRows. Before it reads a block of rows it reserves the block and
// the room to chart all the rows read so far with the table's picks
// (Build takes that room first, so the rows read are rows that chart);
// when the chart budget is short it stops early and a later Extend
// tries again. Proportional to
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

	t.memCut, t.selfCut = false, false

	_, err := t.g.ScanRows(ctx, t.n, to, t.add)
	if t.freeIfReleased() {
		return ErrReleased
	}

	return err
}

// add appends one grid row; false stops the scan (out of chart memory).
func (t *Table) add(row []any) bool {
	if t.n&blockMask == 0 && !t.reserveWithRoom(t.blockCost, t.room(t.n+blockRows)) {
		return false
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
	i := int(t.n)
	if t.xNum {
		t.xs.push(i, xv)
	} else {
		t.xg.push(i, xc)
	}

	if t.bi >= 0 {
		t.bk.push(i, bc)
	}

	for j, c := range t.ycols {
		v, _ := results.LeafValue(row, c)
		t.yv[j].push(c.Type, v)
	}

	t.n++
}

// reserveWithRoom reserves bytes and grows the held room to room, all or
// nothing. When refused it records whose the shortfall is: other
// holders' (memCut), or the table's own size (selfCut: it would not fit
// an empty budget either).
func (t *Table) reserveWithRoom(bytes, room int64) bool {
	more := max(room-t.roomHeld, 0)
	if t.mem.reserve(bytes + more) {
		t.roomHeld += more

		return true
	}

	switch {
	case t.released.Load():
	case t.mem.reserved()+bytes+more > t.mem.b.max:
		t.selfCut = true
	default:
		t.memCut = true
	}

	return false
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

	// One copy of each distinct text, shared by the key, the label shown
	// and the display map, and each copy counted.
	base := label(typ, v)
	shown := base

	if n := d.shown[base]; n > 0 {
		shown += " (" + strconv.Itoa(n+1) + ")"
	}

	cost := int64(len(base)) + labelOverhead
	if shown != base {
		cost += int64(len(shown))
	}

	if v != nil && key != base {
		cost += int64(len(key))
	}

	if !t.reserveWithRoom(cost, t.roomFor(t.n, t.groupsFor(t.n)+1)) {
		return codeMem
	}

	c := int32(len(d.labels))  //nolint:gosec // below d.max, at most MaxBreakdown
	base = strings.Clone(base) // do not keep the row's memory

	if shown == base {
		shown = base
	}

	switch {
	case v == nil:
		d.null = c
	case key == base:
		d.idx[base] = c
	default:
		d.idx[strings.Clone(key)] = c
	}

	d.shown[base]++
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
