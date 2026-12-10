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
	cells []Cell
	lines []int32
	// extent is how many of the row's lines the column's nested table
	// covers: the lines of its outermost repeated field, or 1 for a column
	// outside any array. The grid rules the lines it covers.
	extent int32
}

// at returns the cell on a line; lines without one are Blank.
func (c *column) at(line int) Cell {
	if c.lines == nil {
		return cellAt(c.cells, line)
	}

	i, ok := slices.BinarySearch(c.lines, int32(min(line, math.MaxInt32))) //nolint:gosec // clamped
	if !ok {
		return Cell{Kind: Blank}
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

	r := renderer{sparse: make([]column, cols), lines: Lines(fields, row)}
	r.row(fields, row)
	r.extents(fields, row)

	for i := range r.sparse {
		if c := &r.sparse[i]; len(c.cells) == r.lines { // ascending and unique: line i at i
			c.lines = nil
		}
	}

	return r.sparse
}

// renderer writes a row's cells into dense columns (cells) or sparse ones.
type renderer struct {
	cells  [][]Cell
	sparse []column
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
	l := int32(line) //nolint:gosec // line < lines ≤ MaxLinesPerRow

	if n := len(sc.lines); n == 0 || sc.lines[n-1] < l {
		sc.lines, sc.cells = append(sc.lines, l), append(sc.cells, c)

		return
	}

	i, found := slices.BinarySearch(sc.lines, l)
	if found {
		sc.cells[i] = c

		return
	}

	sc.lines, sc.cells = slices.Insert(sc.lines, i, l), slices.Insert(sc.cells, i, c)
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

	cur := line
	for _, it := range items {
		if cur >= r.lines {
			break
		}

		cur += r.elem(f, it, col, cur)
	}

	return cur - line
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
