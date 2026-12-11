//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// recordSrc has records of 3, 1 and 2 lines. Column "a" is ruled under
// every line of a record but its last; column "b" never is.
type recordSrc struct{}

var recordOf = []int{0, 0, 0, 1, 2, 2}

func (recordSrc) NumberOfRows() int                      { return len(recordOf) }
func (recordSrc) CellText(_ int, column string) CellText { return CellText{Text: column} }
func (recordSrc) RowSeparator(row int) bool {
	return row == len(recordOf)-1 || recordOf[row+1] != recordOf[row]
}
func (recordSrc) MultiLine() bool        { return true }
func (recordSrc) RecordBand(row int) int { return recordOf[row] & 1 }
func (s recordSrc) CellRule(row int, column string) bool {
	return column == "a" && !s.RowSeparator(row)
}

// TestRecordRowsBandAndRules checks that a record table colours each
// record's lines with one zebra band, follows the zebra setting, and
// rules only the cells the source reports, with and without cell
// selection.
func TestRecordRowsBandAndRules(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		defer SetZebraRows(true)

		SetZebraRows(true)

		win := NewWindow("record-rows", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		for _, opts := range []TableOptions{{}, {CellSelection: true}} {
			checkRecordRows(t, win, opts)
		}
	})
}

// flatRecordSrc is recordSrc as a flat result (MultiLine false).
type flatRecordSrc struct{ recordSrc }

func (flatRecordSrc) MultiLine() bool { return false }

// TestRowViewClasses checks each table mode's row view class: only a
// source whose records span several lines gets record rows (with a rules
// view), and only cell-selecting rows stay unemphasized.
func TestRowViewClasses(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("row-classes", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		for _, c := range []struct {
			name string
			src  TableSource
			opts TableOptions
			want string
		}{
			{"plain", echoSrc{rows: 6}, TableOptions{}, "BQUIGridRowView"},
			{"plain cells", echoSrc{rows: 6}, TableOptions{CellSelection: true}, "BQUICellGridRowView"},
			{"records", recordSrc{}, TableOptions{}, "BQUIRecordGridRowView"},
			{"records cells", recordSrc{}, TableOptions{CellSelection: true}, "BQUICellRecordGridRowView"},
			{"flat", flatRecordSrc{}, TableOptions{}, "BQUIGridRowView"},
			{"flat cells", flatRecordSrc{}, TableOptions{CellSelection: true}, "BQUICellGridRowView"},
		} {
			tbl := NewTable(c.src, c.opts)
			AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
			tbl.SetColumns([]TableColumn{{ID: "a", Width: 100}, {ID: "b", Width: 100}})
			tbl.Reload()
			objc.Msg(tbl.View, "layoutSubtreeIfNeeded")

			for row := range 3 {
				rv := objc.Msg(tbl.View, "rowViewAtRow:makeIfNecessary:", int64(row), true)
				if got := objc.GoString(objc.Msg(objc.Msg(rv, "class"), "description")); got != c.want {
					t.Errorf("%s row %d: class %s, want %s", c.name, row, got, c.want)
				}

				if _, rules := tbl.RecordRowState(row); rules != (c.want == "BQUIRecordGridRowView" || c.want == "BQUICellRecordGridRowView") {
					t.Errorf("%s row %d: rules view %v", c.name, row, rules)
				}

				// AppKit's own isEmphasized keeps what it is set to.
				objc.Msg(rv, "setEmphasized:", true)

				if got := objc.Send[bool](rv, "isEmphasized"); got == c.opts.CellSelection {
					t.Errorf("%s row %d: emphasized %v after setEmphasized:YES", c.name, row, got)
				}
			}

			objc.Msg(tbl.Scroll, "removeFromSuperview")
		}
	})
}

// checkRecordRows runs TestRecordRowsBandAndRules's checks on a record
// table made with opts in win.
func checkRecordRows(t *testing.T, win objc.ID, opts TableOptions) {
	t.Helper()

	tbl := NewTable(recordSrc{}, opts)
	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
	tbl.SetColumns([]TableColumn{{ID: "a", Width: 100}, {ID: "b", Width: 100}})
	tbl.Reload()
	objc.Msg(tbl.View, "layoutSubtreeIfNeeded")

	defer objc.Msg(tbl.Scroll, "removeFromSuperview")

	stripes := objc.Msg(objc.Cls("NSColor"), "alternatingContentBackgroundColors")
	band := func(i int) objc.ID { return objc.Msg(stripes, "objectAtIndex:", uint64(i)) }

	for row, rec := range recordOf {
		bg, rules := tbl.RecordRowState(row)
		if !rules {
			t.Errorf("cells %v: row %d has no rules view", opts.CellSelection, row)
		}

		if !objc.Send[bool](bg, "isEqual:", band(rec&1)) {
			t.Errorf("cells %v: row %d (record %d): background is not band %d", opts.CellSelection, row, rec, rec&1)
		}
	}

	// Row 0 is ruled under "a" only; row 2 ends its record (the
	// separator's line) and has no rules.
	for _, c := range []struct {
		row       int
		col       string
		wantRuled bool
	}{{0, "a", true}, {0, "b", false}, {1, "a", true}, {2, "a", false}} {
		if got := ruleInk(t, tbl, c.row, c.col); got != c.wantRuled {
			t.Errorf("cells %v: row %d column %s ruled = %v, want %v", opts.CellSelection, c.row, c.col, got, c.wantRuled)
		}
	}

	if opts.CellSelection {
		// The cells keep their text colours on a selected row: the row is
		// never emphasized (cellRowViewClass).
		rv := objc.Msg(tbl.View, "rowViewAtRow:makeIfNecessary:", int64(0), true)
		objc.Msg(rv, "setEmphasized:", true)

		if objc.Send[bool](rv, "isEmphasized") {
			t.Error("a cell-selecting record row is emphasized")
		}
	}

	SetZebraRows(false)

	if bg, _ := tbl.RecordRowState(3); objc.Send[bool](bg, "isEqual:", band(1)) {
		t.Errorf("cells %v: zebra off: record 1 still shows band 1", opts.CellSelection)
	}

	SetZebraRows(true)

	if bg, _ := tbl.RecordRowState(3); !objc.Send[bool](bg, "isEqual:", band(1)) {
		t.Errorf("cells %v: zebra back on: record 1 does not show band 1", opts.CellSelection)
	}
}

// ruleInk reports whether the rules view of row draws in the bottom pixel
// row under column col.
func ruleInk(t *testing.T, tbl *Table, row int, col string) bool {
	t.Helper()

	rv := objc.Msg(tbl.View, "rowViewAtRow:makeIfNecessary:", int64(row), true)

	rec, ok := rowRecords.Get(rv)
	if !ok {
		t.Fatalf("row %d: no record state", row)
	}

	b := objc.Send[Rect](rec.rules, "bounds")
	rep := objc.Msg(rec.rules, "bitmapImageRepForCachingDisplayInRect:", b)
	objc.Msg(rec.rules, "cacheDisplayInRect:toBitmapImageRep:", b, rep)

	pw, ph := objc.Send[int64](rep, "pixelsWide"), objc.Send[int64](rep, "pixelsHigh")
	scale := float64(pw) / b.Size.Width
	c := objc.Send[Rect](tbl.View, "rectOfColumn:", objc.Send[int64](tbl.View, "columnWithIdentifier:", objc.String(col)))
	x := int64((c.Origin.X + c.Size.Width/2) * scale)

	// colorAtX:y: counts rows from the top; the rule is the bottom point.
	return objc.Send[float64](objc.Msg(rep, "colorAtX:y:", x, ph-1), "alphaComponent") > 0
}

// longRecordSrc has many records of 12 lines each, more than a window
// shows, so scrolling recycles row views across records of both bands.
type longRecordSrc struct{}

const longRecordLines = 12

func (longRecordSrc) NumberOfRows() int                      { return 200 * longRecordLines }
func (longRecordSrc) CellText(_ int, column string) CellText { return CellText{Text: column} }
func (longRecordSrc) RowSeparator(row int) bool              { return row%longRecordLines == longRecordLines-1 }
func (longRecordSrc) MultiLine() bool                        { return true }
func (longRecordSrc) RecordBand(row int) int                 { return row / longRecordLines & 1 }
func (longRecordSrc) CellRule(int, string) bool              { return false }

// TestRecordBandsWhileScrolling checks that every row view a record table
// prepares shows its own record's band after scrolls of mixed lengths,
// which recycle row views between rows of either parity and record.
func TestRecordBandsWhileScrolling(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		defer SetZebraRows(true)

		SetZebraRows(true)

		win := NewWindow("record-scroll", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		for _, opts := range []TableOptions{{}, {CellSelection: true}} {
			checkRecordBandsWhileScrolling(t, win, opts)
		}
	})
}

func checkRecordBandsWhileScrolling(t *testing.T, win objc.ID, opts TableOptions) {
	t.Helper()

	src := longRecordSrc{}
	tbl := NewTable(src, opts)
	AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
	tbl.SetColumns([]TableColumn{{ID: "a", Width: 100}, {ID: "b", Width: 100}})
	tbl.Reload()
	objc.Msg(win, "orderFront:", objc.Nil)

	defer objc.Msg(tbl.Scroll, "removeFromSuperview")

	stripes := objc.Msg(objc.Cls("NSColor"), "alternatingContentBackgroundColors")
	clip := objc.Msg(tbl.Scroll, "contentView")
	rowH := objc.Send[float64](tbl.View, "rowHeight") + objc.Send[Size](tbl.View, "intercellSpacing").Height
	y := 0.0
	bad := 0

	// Steps in rows: slow (1), odd (3, 5, 7), a record and more (13, 25).
	steps := []float64{1, 1, 1, 3, 5, 1, 7, 13, 1, 1, 25, 3, 1, -1, -3, -1, -7, -13, 1, 5}

	for round := range 6 {
		for i, step := range steps {
			y = max(0, y+step*rowH)
			objc.Msg(clip, "scrollToPoint:", Point{X: 0, Y: y})
			objc.Msg(tbl.Scroll, "reflectScrolledClipView:", clip)
			objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
			objc.Msg(win, "displayIfNeeded")

			rows := objc.Send[nsRange](tbl.View, "rowsInRect:", objc.Send[Rect](tbl.View, "visibleRect"))
			for r := int(rows.Location); r < int(rows.Location+rows.Length); r++ {
				rv := objc.Msg(tbl.View, "rowViewAtRow:makeIfNecessary:", int64(r), false)
				if rv == objc.Nil {
					continue
				}

				want := objc.Msg(stripes, "objectAtIndex:", uint64(src.RecordBand(r)))
				if !objc.Send[bool](objc.Msg(rv, "backgroundColor"), "isEqual:", want) {
					if bad++; bad <= 10 {
						t.Errorf("cells %v: round %d step %d: row %d (record %d) does not show band %d",
							opts.CellSelection, round, i, r, r/longRecordLines, src.RecordBand(r))
					}
				}
			}
		}
	}

	if bad > 10 {
		t.Errorf("cells %v: %d row checks in all showed the wrong band", opts.CellSelection, bad)
	}
}
