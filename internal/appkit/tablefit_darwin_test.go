//go:build darwin

package appkit

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// fitSrc serves short texts, with one wide text per column at a given row.
type fitSrc struct {
	rows int
	wide map[string]int // column → row of its wide text
}

func (s *fitSrc) NumberOfRows() int { return s.rows }

func (s *fitSrc) CellText(row int, column string) CellText {
	if r, ok := s.wide[column]; ok && r == row {
		return CellText{Text: strings.Repeat("W", 20)}
	}

	return CellText{Text: "ab"}
}

func (*fitSrc) RowSeparator(int) bool { return true }

func newFitTable(t *testing.T, src *fitSrc) (*Table, func()) {
	t.Helper()
	objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

	tbl := NewTable(src, TableOptions{AutoFit: true})
	win := NewWindow("table-fit-test", MakeRect(0, 0, 900, 300))
	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
	tbl.SetColumns([]TableColumn{
		{ID: "g", Title: "Row", Width: 56, MinWidth: 32, Fixed: true},
		{ID: "a", Title: "A", Width: 48, MinWidth: 48},
		{ID: "b", Title: "B", Width: 48, MinWidth: 48},
	})

	return tbl, func() { objc.Msg(win, "close") }
}

func TestTableAutoFit(t *testing.T) {
	src := &fitSrc{rows: 100, wide: map[string]int{"a": 150, "b": 250}}

	var tbl *Table

	var short, widened, b float64

	onMain(t, func() {
		var done func()
		tbl, done = newFitTable(t, src)

		t.Cleanup(func() { onMain(t, done) })

		// Fitted when the columns are set.
		short = tbl.ColumnWidth("a")
		if short != tbl.FitWidth("a") || short != DefaultFitLimits.Min {
			t.Errorf("a = %v at SetColumns, want the fit %v (the minimum)", short, tbl.FitWidth("a"))
		}

		src.rows = 300
		tbl.NoteRowsChanged()
	})
	onMain(t, func() {
		// a's wide text (row 150) is inside the 200-row sample; b's (row
		// 250, the control) is not.
		widened, b = tbl.ColumnWidth("a"), tbl.ColumnWidth("b")
		if widened <= short || widened != tbl.FitWidth("a") {
			t.Errorf("a = %v after rows arrived, want wider than %v (fit %v)", widened, short, tbl.FitWidth("a"))
		}

		if b != short {
			t.Errorf("b = %v, want %v: its wide text is past the sample", b, short)
		}

		if g := tbl.ColumnWidth("g"); g != 56 {
			t.Errorf("fixed column = %v, want 56", g)
		}

		SetGridFontSize(20)
		tbl.Reload()
	})
	onMain(t, func() {
		defer func() {
			SetGridFontSize(12)
			tbl.Reload()
		}()

		if w := tbl.ColumnWidth("a"); w <= widened {
			t.Errorf("a = %v at font 20, want wider than %v at 12", w, widened)
		}
	})
	onMain(t, func() {
		if w := tbl.ColumnWidth("a"); w != widened {
			t.Errorf("a = %v back at font 12, want %v", w, widened)
		}
	})
}

func TestTableKeepsHandSizedColumn(t *testing.T) {
	src := &fitSrc{rows: 100, wide: map[string]int{"a": 10, "b": 10}}

	var (
		tbl  *Table
		fitA float64
	)

	onMain(t, func() {
		var done func()
		tbl, done = newFitTable(t, src)

		t.Cleanup(func() { onMain(t, done) })

		fitA = tbl.ColumnWidth("a")

		// A resize by code is not the user's.
		tbl.SetColumnWidth("a", 30+DefaultFitLimits.Min)

		if tbl.UserSized("a") {
			t.Error("a resize by code marked the column as hand-sized")
		}

		colA, colB := tbl.colByID["a"], tbl.colByID["b"]
		idxA := objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String("a"))

		// Not a drag (-1), or a drag of another column: not the user's.
		tbl.noteColumnResized(colB, -1)
		tbl.noteColumnResized(colB, idxA)

		if tbl.UserSized("b") {
			t.Error("b marked as hand-sized by a resize the user did not make")
		}

		tbl.noteColumnResized(colA, idxA)
		tbl.SetColumnWidth("a", 70)
		tbl.Reload()
		src.rows = 150
		tbl.NoteRowsChanged()
	})
	onMain(t, func() {
		if w := tbl.ColumnWidth("a"); w != 70 || !tbl.UserSized("a") {
			t.Errorf("hand-sized a = %v (user sized %v) after reload and rows, want 70", w, tbl.UserSized("a"))
		}

		if w := tbl.ColumnWidth("b"); w != tbl.FitWidth("b") {
			t.Errorf("b = %v, want its fit %v", w, tbl.FitWidth("b"))
		}

		tbl.ResetColumnWidths()

		if w := tbl.ColumnWidth("a"); w != fitA || tbl.UserSized("a") {
			t.Errorf("a = %v after reset (user sized %v), want the fit %v", w, tbl.UserSized("a"), fitA)
		}

		tbl.noteColumnResized(tbl.colByID["a"], objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String("a")))
		tbl.SetColumnWidth("a", 70)
		tbl.SetColumns(tbl.cols)

		if w := tbl.ColumnWidth("a"); w != fitA || tbl.UserSized("a") {
			t.Errorf("a = %v after SetColumns (user sized %v), want the fit %v", w, tbl.UserSized("a"), fitA)
		}
	})
}

// Rows appended at the end keep the widths; the control, a Reload with the
// same rows, refits.
func TestTableAppendKeepsWidths(t *testing.T) {
	src := &fitSrc{rows: 50, wide: map[string]int{"a": 60}}

	var (
		tbl    *Table
		before float64
	)

	onMain(t, func() {
		var done func()
		tbl, done = newFitTable(t, src)

		t.Cleanup(func() { onMain(t, done) })

		before = tbl.ColumnWidth("a")
		src.rows = 100
		tbl.NoteRowsAppended()
	})
	onMain(t, func() {
		if w := tbl.ColumnWidth("a"); w != before {
			t.Errorf("a = %v after a page was appended, want %v", w, before)
		}

		tbl.Reload()
	})
	onMain(t, func() {
		if w := tbl.ColumnWidth("a"); w <= before {
			t.Errorf("a = %v after a reload, want wider than %v", w, before)
		}
	})
}
