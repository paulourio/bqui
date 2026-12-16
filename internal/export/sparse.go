package export

import (
	"math"

	"github.com/paulourio/bqui/internal/results"
)

// sparseCol holds one leaf column's non-nil values inside the active window
// and the ascending window-relative line offsets where they sit, avoiding
// dense cols × lines matrices and full-row MaxSheetRows materialization.
type sparseCol struct {
	lines []int32
	vals  []any
}

const (
	sparseWindowLines = 4096
	maxSparseColCap   = sparseWindowLines
)

type sparseField struct {
	repeated    bool
	isStruct    bool
	nestedArray bool // isStruct with at least one repeated descendant
	leafCols    int
	children    []sparseField

	// Window resume cursor for nestedArray fields: skips elements that
	// completely finished at <= previous winEnd so multi-window exports stay
	// O(lines) instead of re-walking 0..winStart on every window.
	curPtr      *any
	curLen      int
	curBaseLine int
	curIdx      int
	curLine     int
}

// sparseRow lays out one logical row into reusable per-column sparse window
// buffers with read cursors so CSV and XLSX writers stream arbitrarily tall
// rows in O(cols × sparseWindowLines) memory and O(lines) time.
type sparseRow struct {
	plan   []sparseField
	cols   []results.Column
	sparse []sparseCol
	cur    []int
	multi  []int // columns with at least one value on window line > 0
	flat   bool  // true when no leaf column has a repeated ancestor
}

func newSparseRow(fields []results.Field, cols []results.Column) sparseRow {
	flat := true
	for _, c := range cols {
		if c.Repeated {
			flat = false

			break
		}
	}

	sr := sparseRow{plan: compileSparseFields(fields), cols: cols, flat: flat}
	if !flat {
		sr.sparse = make([]sparseCol, len(cols))
		sr.cur = make([]int, len(cols))
	}

	return sr
}

func compileSparseFields(fields []results.Field) []sparseField {
	if len(fields) == 0 {
		return nil
	}

	out := make([]sparseField, len(fields))
	for i, f := range fields {
		sf := sparseField{
			repeated: f.Repeated,
			isStruct: len(f.Fields) > 0 && results.IsStructType(f.Type),
		}
		if sf.isStruct {
			sf.children = compileSparseFields(f.Fields)
			for j := range sf.children {
				sf.leafCols += sf.children[j].leafCols
				if sf.children[j].repeated || sf.children[j].nestedArray {
					sf.nestedArray = true
				}
			}
		} else {
			sf.leafCols = 1
		}

		out[i] = sf
	}

	return out
}

func resetSparseCursors(plan []sparseField) {
	for i := range plan {
		plan[i].curPtr = nil
		plan[i].curLen = 0
		plan[i].curBaseLine = 0
		plan[i].curIdx = 0
		plan[i].curLine = 0
		if len(plan[i].children) > 0 {
			resetSparseCursors(plan[i].children)
		}
	}
}

// countLines returns the unclipped flattened line count of row (0 when the
// schema has no leaf columns). Sums saturate at math.MaxInt.
func (sr *sparseRow) countLines(row []any) int {
	if len(sr.cols) == 0 {
		return 0
	}

	if sr.flat {
		return 1
	}

	return fullLines(sr.plan, row)
}

func fullLines(plan []sparseField, row []any) int {
	n := 1

	for i := range plan {
		var v any
		if i < len(row) {
			v = row[i]
		}

		n = max(n, fullFieldLines(&plan[i], v))
	}

	return n
}

func fullFieldLines(sf *sparseField, v any) int {
	if !sf.repeated {
		return fullElemLines(sf, v)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		return 1
	}

	if !sf.nestedArray {
		return len(items)
	}

	n := 0
	for _, it := range items {
		el := fullElemLines(sf, it)
		if el > math.MaxInt-n {
			return math.MaxInt
		}

		n += el
	}

	return n
}

func fullElemLines(sf *sparseField, v any) int {
	if !sf.isStruct || v == nil {
		return 1
	}

	s, _ := v.([]any)

	return fullLines(sf.children, s)
}

// loadWindow populates sr with the non-nil leaf values of row that fall in
// logical lines [winStart, winEnd), storing window-relative offsets
// [0, winEnd-winStart) in each column.
func (sr *sparseRow) loadWindow(row []any, winStart, winEnd int) {
	if len(sr.cols) == 0 || sr.flat || winStart >= winEnd {
		return
	}

	if winStart == 0 {
		resetSparseCursors(sr.plan)
	}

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
	for i := range sr.plan {
		var v any
		if i < len(row) {
			v = row[i]
		}

		sr.fillField(&sr.plan[i], v, col, 0, winStart, winEnd)
		col += sr.plan[i].leafCols
	}

	sr.multi = sr.multi[:0]

	for i := range sr.sparse {
		ls := sr.sparse[i].lines
		if len(ls) > 1 || (len(ls) == 1 && ls[0] > 0) {
			sr.multi = append(sr.multi, i)
		}
	}
}

func (sr *sparseRow) fillField(sf *sparseField, v any, col, line, winStart, winEnd int) (int, bool) {
	if !sf.repeated {
		return sr.fillElem(sf, v, col, line, winStart, winEnd)
	}

	items, _ := v.([]any)
	if len(items) == 0 {
		return 1, true
	}

	if !sf.nestedArray {
		kStart := max(0, winStart-line)
		kEnd := min(len(items), winEnd-line)
		for k := kStart; k < kEnd; k++ {
			sr.fillElem(sf, items[k], col, line+k, winStart, winEnd)
		}

		return len(items), true
	}

	startIdx, cur := 0, line
	firstPtr := &items[0]
	if winStart > 0 && sf.curPtr == firstPtr && sf.curLen == len(items) && sf.curBaseLine == line && sf.curLine <= winStart {
		startIdx, cur = sf.curIdx, sf.curLine
	}

	for k := startIdx; k < len(items); k++ {
		if cur >= winEnd {
			return cur - line, false
		}

		used, complete := sr.fillElem(sf, items[k], col, cur, winStart, winEnd)
		nextCur := math.MaxInt
		if used <= math.MaxInt-cur {
			nextCur = cur + used
		}

		if complete && nextCur <= winEnd {
			sf.curPtr, sf.curLen, sf.curBaseLine, sf.curIdx, sf.curLine = firstPtr, len(items), line, k+1, nextCur
		} else {
			sf.curPtr, sf.curLen, sf.curBaseLine, sf.curIdx, sf.curLine = firstPtr, len(items), line, k, cur

			return nextCur - line, false
		}

		cur = nextCur
	}

	return cur - line, true
}

func (sr *sparseRow) fillElem(sf *sparseField, v any, col, line, winStart, winEnd int) (int, bool) {
	if !sf.isStruct {
		if v != nil && line >= winStart && line < winEnd {
			sc := &sr.sparse[col]
			sc.lines = append(sc.lines, int32(line-winStart)) //nolint:gosec // < sparseWindowLines
			sc.vals = append(sc.vals, v)
		}

		return 1, true
	}

	if v == nil {
		return 1, true
	}

	s, _ := v.([]any)
	used, complete, c := 1, true, col

	for i := range sf.children {
		var sv any
		if i < len(s) {
			sv = s[i]
		}

		subUsed, subComplete := sr.fillField(&sf.children[i], sv, c, line, winStart, winEnd)
		used = max(used, subUsed)
		complete = complete && subComplete
		c += sf.children[i].leafCols
	}

	return used, complete
}
