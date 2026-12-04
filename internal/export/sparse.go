package export

import "github.com/paulourio/bqui/internal/results"

// sparseCol holds one leaf column's non-nil values and the ascending visual
// line numbers where they sit, avoiding dense cols × lines matrices.
type sparseCol struct {
	lines []int32
	vals  []any
}

const maxSparseColCap = 4096

// sparseRow lays out one logical row into reusable per-column sparse buffers
// with read cursors so CSV and XLSX writers avoid results.Render's dense
// cols × lines allocations and per-row scratch slices.
type sparseRow struct {
	fields []results.Field
	cols   []results.Column
	sparse []sparseCol
	cur    []int
	multi  []int // columns with at least one value on line > 0
	lines  int
	flat   bool // true when no leaf column has a repeated ancestor
}

func newSparseRow(fields []results.Field, cols []results.Column) sparseRow {
	flat := true
	for _, c := range cols {
		if c.Repeated {
			flat = false

			break
		}
	}

	sr := sparseRow{fields: fields, cols: cols, flat: flat}
	if !flat {
		sr.sparse = make([]sparseCol, len(cols))
		sr.cur = make([]int, len(cols))
	}

	return sr
}

// load populates sr from row and returns the visual line count (0 when the
// schema has no leaf columns). For flat schemas it does no work beyond
// returning 1; callers read directly via results.LeafValue.
func (sr *sparseRow) load(row []any) int {
	if len(sr.cols) == 0 {
		sr.lines = 0

		return 0
	}

	if sr.flat {
		sr.lines = 1

		return 1
	}

	sr.lines = results.Lines(sr.fields, row)

	for i := range sr.sparse {
		sc := &sr.sparse[i]
		if cap(sc.vals) > maxSparseColCap {
			sc.lines, sc.vals = nil, nil
		} else {
			sc.lines = sc.lines[:0]
			sc.vals = sc.vals[:0]
		}

		sr.cur[i] = 0
	}

	col := 0
	for i, f := range sr.fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		sr.fillField(f, v, col, 0)
		col += fieldLeafCount(f)
	}

	sr.multi = sr.multi[:0]

	for i := range sr.sparse {
		ls := sr.sparse[i].lines
		if len(ls) > 1 || (len(ls) == 1 && ls[0] > 0) {
			sr.multi = append(sr.multi, i)
		}
	}

	return sr.lines
}

func (sr *sparseRow) fillField(f results.Field, v any, col, line int) int {
	if !f.Repeated {
		return sr.fillElem(f, v, col, line)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		return 1
	}

	cur := line
	for _, it := range items {
		if cur >= sr.lines {
			break
		}

		cur += sr.fillElem(f, it, col, cur)
	}

	return cur - line
}

func (sr *sparseRow) fillElem(f results.Field, v any, col, line int) int {
	if !results.IsStructType(f.Type) || len(f.Fields) == 0 {
		if v != nil && line < sr.lines {
			sc := &sr.sparse[col]
			sc.lines = append(sc.lines, int32(line)) //nolint:gosec // line < MaxLinesPerRow
			sc.vals = append(sc.vals, v)
		}

		return 1
	}

	if v == nil {
		return 1
	}

	s, _ := v.([]any)
	used, c := 1, col

	for i, sub := range f.Fields {
		var sv any
		if i < len(s) {
			sv = s[i]
		}

		used = max(used, sr.fillField(sub, sv, c, line))
		c += fieldLeafCount(sub)
	}

	return used
}

func fieldLeafCount(f results.Field) int {
	if !results.IsStructType(f.Type) || len(f.Fields) == 0 {
		return 1
	}

	n := 0
	for _, c := range f.Fields {
		n += fieldLeafCount(c)
	}

	return n
}
