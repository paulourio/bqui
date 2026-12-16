package results

import (
	"math"
	"slices"
)

// CellKind distinguishes what a grid cell shows.
type CellKind uint8

// Cell kinds.
const (
	// Blank is a continuation line: the value lives on an earlier line, or a
	// sibling array is shorter, or an empty array's later columns.
	Blank CellKind = iota
	// Value holds a non-NULL value.
	Value
	// Null is an explicit SQL NULL.
	Null
	// Empty marks an empty (or NULL) array, in its first column; the
	// grid shows "0 rows" there and copies leave it blank.
	Empty
)

// Cell is one rendered grid cell.
type Cell struct {
	Kind CellKind
	V    any
}

// MaxLinesPerRow caps how many visual lines one logical row may take; rows
// beyond it are truncated (the value inspector shows them in full).
const MaxLinesPerRow = 10_000

// Lines returns how many visual lines a row occupies in the console layout:
//
//	lines(scalar)   = 1
//	lines(STRUCT)   = max(lines(children)), 1 if NULL
//	lines(REPEATED) = Σ lines(element), 1 if empty
func Lines(fields []Field, row []any) int {
	n := 1

	for i, f := range fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		n = max(n, fieldLines(f, v))
	}

	return min(n, MaxLinesPerRow)
}

func fieldLines(f Field, v any) int {
	if !f.Repeated {
		return elemLines(f, v)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		return 1
	}

	n := 0
	for _, it := range items {
		n += elemLines(f, it)
	}

	return n
}

func elemLines(f Field, v any) int {
	if !IsStructType(f.Type) || len(f.Fields) == 0 || v == nil {
		return 1
	}

	s, _ := v.([]any)
	n := 1

	for i, c := range f.Fields {
		var cv any
		if i < len(s) {
			cv = s[i]
		}

		n = max(n, fieldLines(c, cv))
	}

	return n
}

// Render lays out one row: cells[col][line] for every leaf column and each
// of the row's lines. Values sit on the line where their element starts;
// everything else is Blank.
func Render(fields []Field, row []any) [][]Cell {
	lines := Lines(fields, row)
	cols := 0

	for _, f := range fields {
		cols += leafCount(f)
	}

	cells := make([][]Cell, cols)
	backing := make([]Cell, cols*lines)

	for c := range cells {
		cells[c] = backing[c*lines : (c+1)*lines]
	}

	r := renderer{cells: cells, lines: lines}
	r.row(fields, row)

	return cells
}

// column is one leaf column of a rendered row, holding only its non-blank
// cells: cells[i] sits on line lines[i] (ascending). A column with a cell
// on every line drops the index (lines == nil, cells[line]).
type column struct {
	cells   []Cell
	lines   []int32
	payload int64 // heap bytes retained behind cells' non-nil values
	// extent is how many of the row's lines the column's nested table
	// covers: the lines of its outermost repeated field, or 1 for a column
	// outside any array. The grid rules the lines it covers.
	extent int32
}

// lineZero is shared read-only storage for sparse columns with a single cell
// on line 0. Three-index slicing lineZero[:1:1] forces any later append or
// slices.Insert to allocate a fresh backing array instead of mutating lineZero.
var lineZero = [1]int32{0}

// at returns the cell on a line; lines without one are Blank. It is
// small enough to inline into LineCells and Cell: the dense case reads
// cells directly, anything else goes to atSlow.
func (c *column) at(line int) Cell {
	if c.lines == nil && uint(line) < uint(len(c.cells)) {
		return c.cells[line]
	}

	return c.atSlow(line)
}

// atSlow is at for a sparse column, or a line past a dense one.
func (c *column) atSlow(line int) Cell {
	switch {
	case c.lines == nil:
		return Cell{}
	case len(c.lines) == 1:
		if int(c.lines[0]) == line {
			return c.cells[0]
		}

		return Cell{}
	}

	i, ok := slices.BinarySearch(c.lines, int32(min(line, math.MaxInt32))) //nolint:gosec // clamped
	if !ok {
		return Cell{}
	}

	return c.cells[i]
}

// renderColumns lays out a row like Render, keeping each column sparse:
// a wide row of mostly blank lines (500 scalars beside a 10k-element
// array) holds its values, not columns × lines cells.
func renderColumns(fields []Field, row []any) []column {
	cols := 0
	for _, f := range fields {
		cols += leafCount(f)
	}

	return renderRow(fields, row, cols, Lines(fields, row)).cols
}

// renderRow is renderColumns for a row whose leaf column count (cols) and
// line count (lines, from Lines) the caller already knows.
func renderRow(fields []Field, row []any, cols, lines int) *renderedRow {
	r := renderer{sparse: make([]column, cols), lines: lines}
	r.row(fields, row)

	if lines == 1 {
		for i := range r.sparse {
			r.sparse[i].extent = 1
		}
	} else {
		r.extents(fields, row)

		for i := range r.sparse {
			if c := &r.sparse[i]; c.lines != nil && len(c.cells) == r.lines { // ascending and unique: line i at i
				c.lines = nil
			}
		}
	}

	return &renderedRow{cols: r.sparse, lines: lines, slack: r.slack()}
}

// slack counts the cells of the line-0 slab (first) that no column holds
// any more, which the row keeps alive all the same.
func (r *renderer) slack() int {
	if r.first == nil {
		return 0
	}

	unused := len(r.first)

	for i := range r.sparse {
		if c := r.sparse[i].cells; len(c) > 0 && &c[0] == &r.first[i] {
			unused--
		}
	}

	return unused
}

// renderer writes a row's cells into dense columns (cells) or sparse ones.
type renderer struct {
	cells  [][]Cell
	sparse []column
	first  []Cell // lazy per-row 1-cell slab indexed by leaf column
	lines  int
}

func (r *renderer) row(fields []Field, row []any) {
	col := 0

	for i, f := range fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		r.field(f, v, col, 0)
		col += leafCount(f)
	}
}

// extents sets each sparse column's extent (see column).
func (r *renderer) extents(fields []Field, row []any) {
	col := 0

	for i, f := range fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		r.extent(f, v, col)
		col += leafCount(f)
	}
}

func (r *renderer) extent(f Field, v any, col int) {
	n := leafCount(f)

	switch {
	case f.Repeated:
		ext := int32(min(fieldLines(f, v), r.lines)) //nolint:gosec // ≤ MaxLinesPerRow
		for c := range n {
			r.sparse[col+c].extent = ext
		}
	case IsStructType(f.Type) && len(f.Fields) > 0:
		s, _ := v.([]any) // a NULL struct leaves every child nil
		for i, sub := range f.Fields {
			var sv any
			if i < len(s) {
				sv = s[i]
			}

			r.extent(sub, sv, col)
			col += leafCount(sub)
		}
	default:
		r.sparse[col].extent = 1
	}
}

func cellPayload(v any) int64 {
	if v == nil {
		return 0
	}

	return valueBytes(v)
}

func (r *renderer) set(col, line int, c Cell) {
	if line >= r.lines {
		return
	}

	if r.sparse == nil {
		r.cells[col][line] = c

		return
	}

	// Lines arrive in ascending order per column (elements are laid out
	// top to bottom); the search keeps it correct regardless.
	sc := &r.sparse[col]
	if len(sc.cells) == 0 && line == 0 {
		if r.first == nil {
			r.first = make([]Cell, len(r.sparse))
		}

		r.first[col] = c
		sc.cells = r.first[col : col+1 : col+1]
		sc.payload = cellPayload(c.V)

		if r.lines > 1 {
			sc.lines = lineZero[:1:1]
		}

		return
	}

	// A column with cells and no lines is dense (cells[i] is line i): the
	// line-0 slab of a one-line row, or a leaf run that fills the row. A
	// second set of one of its lines overwrites the cell; appending would
	// leave more cells than lines.
	if sc.lines == nil && line < len(sc.cells) {
		sc.payload += cellPayload(c.V) - cellPayload(sc.cells[line].V)
		sc.cells[line] = c

		return
	}

	l := int32(line) //nolint:gosec // line < lines ≤ MaxLinesPerRow

	if n := len(sc.lines); n == 0 || sc.lines[n-1] < l {
		sc.lines, sc.cells = append(sc.lines, l), append(sc.cells, c)
		sc.payload += cellPayload(c.V)

		return
	}

	i, found := slices.BinarySearch(sc.lines, l)
	if found {
		sc.payload += cellPayload(c.V) - cellPayload(sc.cells[i].V)
		sc.cells[i] = c

		return
	}

	sc.lines, sc.cells = slices.Insert(sc.lines, i, l), slices.Insert(sc.cells, i, c)
	sc.payload += cellPayload(c.V)
}

// field renders f's value starting at line and returns the lines it used.
func (r *renderer) field(f Field, v any, col, line int) int {
	if !f.Repeated {
		return r.elem(f, v, col, line)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		r.set(col, line, Cell{Kind: Empty}) // "0 rows" in the first leaf, the rest blank

		return 1
	}

	if r.sparse != nil && (!IsStructType(f.Type) || len(f.Fields) == 0) && line < r.lines {
		if n := r.leafRun(&r.sparse[col], items, line); n > 0 {
			return n
		}
	}

	cur := line
	for _, it := range items {
		if cur >= r.lines {
			break
		}

		cur += r.elem(f, it, col, cur)
	}

	return cur - line
}

// leafRun stores a leaf array's elements as the still-empty column sc in
// one cell slice, starting at line, and returns how many lines it filled.
// It returns 0, leaving sc alone, when the run is a single element or sc
// already holds cells; the caller then sets the cells one by one.
func (r *renderer) leafRun(sc *column, items []any, line int) int {
	count := min(len(items), r.lines-line)
	if count <= 1 || len(sc.cells) != 0 {
		return 0
	}

	var payload int64

	cells := make([]Cell, count)
	for k := range count {
		if it := items[k]; it == nil {
			cells[k] = Cell{Kind: Null}
		} else {
			cells[k] = Cell{Kind: Value, V: it}
			payload += valueBytes(it)
		}
	}

	sc.cells = cells
	sc.payload = payload
	if line > 0 || count < r.lines {
		lines := make([]int32, count)
		for k := range count {
			lines[k] = int32(line + k) //nolint:gosec // line+k < r.lines ≤ MaxLinesPerRow
		}

		sc.lines = lines
	}

	return count
}

func (r *renderer) elem(f Field, v any, col, line int) int {
	if !IsStructType(f.Type) || len(f.Fields) == 0 {
		if v == nil {
			r.set(col, line, Cell{Kind: Null})
		} else {
			r.set(col, line, Cell{Kind: Value, V: v})
		}

		return 1
	}

	if v == nil { // NULL struct: every leaf shows null
		for c := range leafCount(f) {
			r.set(col+c, line, Cell{Kind: Null})
		}

		return 1
	}

	s, _ := v.([]any)
	used, c := 1, col

	for i, sub := range f.Fields {
		var sv any
		if i < len(s) {
			sv = s[i]
		}

		used = max(used, r.field(sub, sv, c, line))
		c += leafCount(sub)
	}

	return used
}
