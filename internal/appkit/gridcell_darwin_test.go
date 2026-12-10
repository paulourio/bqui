//go:build darwin

package appkit

import (
	"runtime"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// gridAllocBudget is the most Go heap allocations a grid cell may cost while
// scrolling (row gutter, plain, number and null cells mixed). It keeps
// the bridge work per cell from creeping back up.
const gridAllocBudget = 7.0

const (
	allocCols     = 8
	allocRows     = 100_000
	allocDistinct = 1000
)

// countingSrc serves precomputed cells, so CellText itself allocates nothing,
// and counts the calls to measure allocations per cell.
type countingSrc struct {
	ids   []string
	cells map[string][]CellText
	calls int
}

func newCountingSrc() *countingSrc {
	s := &countingSrc{cells: make(map[string][]CellText, allocCols)}
	color := objc.Retain(RGB(0.1, 0.5, 0.8, 1.0))

	for c := range allocCols {
		id := "c" + strconv.Itoa(c)
		s.ids = append(s.ids, id)
		vals := make([]CellText, allocDistinct)

		for i := range vals {
			n := strconv.Itoa(i * 7919)

			switch c {
			case 0:
				vals[i] = CellText{Text: strconv.Itoa(i + 1), Secondary: true, Right: true}
			case 4:
				vals[i] = CellText{Text: n, Right: true, Color: color}
			case 5:
				vals[i] = CellText{Text: "null", Secondary: true, Italic: true}
			case 6:
				vals[i] = CellText{Text: "mono-" + n, Mono: true}
			default:
				vals[i] = CellText{Text: "value " + n + " in column " + id}
			}
		}

		s.cells[id] = vals
	}

	return s
}

func (*countingSrc) NumberOfRows() int { return allocRows }

func (s *countingSrc) CellText(row int, column string) CellText {
	s.calls++

	return s.cells[column][row%allocDistinct]
}

func (*countingSrc) RowSeparator(row int) bool { return row%3 == 2 }

// recordCountingSrc is countingSrc as a nested results grid: records of
// three lines, each its own zebra band. Columns c5 to c7 are a repeated
// field, ruled under every line; the others are ruled under their value
// line only. With multi false it is a flat result instead (MultiLine),
// which the table draws as a plain one.
type recordCountingSrc struct {
	*countingSrc
	multi bool
}

func (s recordCountingSrc) MultiLine() bool { return s.multi }

func (recordCountingSrc) RecordBand(row int) int { return row / 3 & 1 }

func (recordCountingSrc) CellRule(row int, column string) bool {
	switch column {
	case "c0":
		return false
	case "c5", "c6", "c7":
		return row%3 != 2
	default:
		return row%3 == 0
	}
}

// TestGridCellAllocs measures Go allocations per grid cell over far scroll
// jumps, where every visible cell is prepared again.
func TestGridCellAllocs(t *testing.T) {
	skipInSafeMode(t)
	onMain(t, func() {
		src := newCountingSrc()
		measureGridAllocs(t, src, src, TableOptions{}, nil)
	})
}

// TestGridCellAllocsRecords is TestGridCellAllocs on a results grid of
// nested records (one zebra band per record, cell rules) with a cell
// selection, as the results and preview grids are, under the same budget.
// Master has neither records nor cell selection; its equivalent, the
// plain grid with the same rows selected, measured 6.7 allocations per
// cell on macOS 26 and 27 (2026-12-10).
func TestGridCellAllocsRecords(t *testing.T) {
	skipInSafeMode(t)
	onMain(t, func() {
		measureResultsGridAllocs(t, true)
	})
}

// TestGridCellAllocsFlatResults is TestGridCellAllocsRecords for a flat
// result, which draws as a plain table with cell selection.
func TestGridCellAllocsFlatResults(t *testing.T) {
	skipInSafeMode(t)
	onMain(t, func() {
		measureResultsGridAllocs(t, false)
	})
}

// measureResultsGridAllocs measures a results grid, nested (multi) or
// flat, with zebra rows on and a cell selection over every row, so each
// row the scroll jumps prepare is a selected one.
func measureResultsGridAllocs(t *testing.T, multi bool) {
	t.Helper()

	defer SetZebraRows(zebraRows)

	SetZebraRows(true)

	src := newCountingSrc()
	measureGridAllocs(t, src, recordCountingSrc{src, multi}, TableOptions{CellSelection: true, RowHeader: "c0"},
		func(tbl *Table) { tbl.SelectCells(0, "c2", allocRows-1, "c4") })
}

// measureGridAllocs fills a window with a table of ts (whose cells counter
// counts), runs prepare, and checks the Go allocations per cell over far
// scroll jumps against gridAllocBudget.
func measureGridAllocs(t *testing.T, counter *countingSrc, ts TableSource, opts TableOptions, prepare func(*Table)) {
	t.Helper()

	tbl := NewTable(ts, opts)
	win := NewWindow("grid-allocs", MakeRect(0, 0, 900, 500))
	defer objc.Msg(win, "close")

	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)

	cols := make([]TableColumn, 0, allocCols)
	for _, id := range counter.ids {
		cols = append(cols, TableColumn{ID: id, Title: id, Width: 100})
	}

	tbl.SetColumns(cols)
	tbl.Reload()
	objc.Msg(win, "orderFront:", objc.Nil)

	if prepare != nil {
		prepare(tbl)
	}

	jump := func(row int) {
		objc.Msg(tbl.View, "scrollRowToVisible:", int64(row))
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "displayIfNeeded")
	}

	// Warm up: fill the reuse queue and every lazy cache.
	for i := range 10 {
		jump((i + 1) * 4999)
	}

	var before, after runtime.MemStats

	calls0 := counter.calls

	runtime.ReadMemStats(&before)

	for i := range 40 {
		jump((i*37_123 + 11_000) % allocRows)
	}

	runtime.ReadMemStats(&after)

	cells := counter.calls - calls0
	if cells == 0 {
		// Errorf, not Fatal: Goexit on the main thread hangs the suite.
		t.Error("scroll jumps prepared no cells")

		return
	}

	perCell := float64(after.Mallocs-before.Mallocs) / float64(cells)
	t.Logf("grid cells=%d mallocs=%d allocs/cell=%.2f", cells, after.Mallocs-before.Mallocs, perCell)

	if perCell > gridAllocBudget {
		t.Errorf("allocs per grid cell = %.2f, budget %.1f", perCell, gridAllocBudget)
	}
}

// skipInSafeMode skips allocation budgets that only the objc bridge's fast
// paths meet. The bridge's safety valve turns those paths off
// (BQUI_OBJC_SAFE=1); make vm-test runs this package a second time that
// way, for everything else.
func skipInSafeMode(t *testing.T) {
	t.Helper()

	if objc.SafeMode() {
		t.Skip("objc safe mode: the bridge's fast paths are off")
	}
}

// TestGridCellReuseAppliesChanges fills one cell with a sequence of
// different cells, as reuse does, and checks the text field after each.
func TestGridCellReuseAppliesChanges(t *testing.T) {
	onMain(t, func() {
		orig := GridFontSize()
		defer SetGridFontSize(orig)

		tbl := NewTable(echoSrc{}, TableOptions{})
		cellID := identifierString(&gridCellNS, gridCellID)
		cell := newGridCell(cellID, defaultRowHeight)
		tf := objc.Msg(cell, "textField")

		nullColor := objc.Retain(RGB(0.6, 0.6, 0.6, 1))
		numberColor := objc.Retain(RGB(0.1, 0.4, 0.9, 1))
		spanColor := objc.Retain(RGB(0.8, 0.2, 0.1, 1))

		defer func() {
			for _, c := range []objc.ID{nullColor, numberColor, spanColor} {
				objc.Release(c)
			}
		}()

		label, secondary := SystemColor("labelColor"), SystemColor("secondaryLabelColor")

		type want struct {
			text  string
			font  func() objc.ID
			color objc.ID // nil: not checked (attributed strings)
			align int64
		}

		regular := func() objc.ID { r, _, _ := gridFonts(); return r }
		italic := func() objc.ID { _, i, _ := gridFonts(); return i }
		mono := func() objc.ID { _, _, m := gridFonts(); return m }

		steps := []struct {
			name string
			cell CellText
			want want
		}{
			{"value", CellText{Text: "alpha"}, want{"alpha", regular, label, TextAlignmentLeft}},
			{"null", CellText{Text: "null", Secondary: true, Italic: true, Color: nullColor}, want{"null", italic, nullColor, TextAlignmentLeft}},
			{"null default color", CellText{Text: "null", Secondary: true, Italic: true}, want{"null", italic, secondary, TextAlignmentLeft}},
			{"number", CellText{Text: "42", Right: true, Color: numberColor}, want{"42", regular, numberColor, TextAlignmentRight}},
			{"gutter", CellText{Text: "7", Secondary: true, Right: true}, want{"7", regular, secondary, TextAlignmentRight}},
			{"spans", CellText{Text: `{"a":1}`, Mono: true, Spans: []Span{{Text: `{"a"`, Color: spanColor}, {Text: ":1}"}}}, want{`{"a":1}`, nil, objc.Nil, TextAlignmentLeft}},
			{"plain after spans", CellText{Text: "beta"}, want{"beta", regular, label, TextAlignmentLeft}},
			{"mono", CellText{Text: "gamma", Mono: true}, want{"gamma", mono, label, TextAlignmentLeft}},
			{"font size change", CellText{Text: "delta"}, want{"delta", regular, label, TextAlignmentLeft}},
		}

		for i, step := range steps {
			if step.name == "font size change" {
				SetGridFontSize(20)
			}

			tbl.fillGridCell(cell, i == 0, step.cell)

			got := objc.GoString(objc.Msg(objc.Msg(tf, "attributedStringValue"), "string"))
			if got != step.want.text {
				t.Errorf("%s: text = %q, want %q", step.name, got, step.want.text)
			}

			if step.want.font != nil {
				if f, w := objc.Msg(tf, "font"), step.want.font(); !objc.Send[bool](f, "isEqual:", w) {
					t.Errorf("%s: font = %s %v, want %s %v", step.name,
						objc.GoString(objc.Msg(f, "fontName")), objc.Send[float64](f, "pointSize"),
						objc.GoString(objc.Msg(w, "fontName")), objc.Send[float64](w, "pointSize"))
				}
			}

			if step.want.color != objc.Nil {
				if c := objc.Msg(tf, "textColor"); !objc.Send[bool](c, "isEqual:", step.want.color) {
					t.Errorf("%s: text color = %s, want %s", step.name,
						objc.GoString(objc.Msg(c, "description")), objc.GoString(objc.Msg(step.want.color, "description")))
				}
			}

			if a := objc.Send[int64](tf, "alignment"); a != step.want.align {
				t.Errorf("%s: alignment = %d, want %d", step.name, a, step.want.align)
			}
		}
	})
}
