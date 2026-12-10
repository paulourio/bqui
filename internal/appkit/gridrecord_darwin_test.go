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
func (recordSrc) RecordBand(row int) int { return recordOf[row] & 1 }
func (s recordSrc) CellRule(row int, column string) bool {
	return column == "a" && !s.RowSeparator(row)
}

// TestRecordRowsBandAndRules checks that a record table colours each
// record's lines with one zebra band, follows the zebra setting, and
// rules only the cells the source reports; a plain table keeps AppKit's
// per-line rows.
func TestRecordRowsBandAndRules(t *testing.T) {
	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		defer SetZebraRows(true)

		SetZebraRows(true)

		tbl := NewTable(recordSrc{}, TableOptions{})
		win := NewWindow("record-rows", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "a", Width: 100}, {ID: "b", Width: 100}})
		tbl.Reload()
		objc.Msg(tbl.View, "layoutSubtreeIfNeeded")

		stripes := objc.Msg(objc.Cls("NSColor"), "alternatingContentBackgroundColors")
		band := func(i int) objc.ID { return objc.Msg(stripes, "objectAtIndex:", uint64(i)) }

		for row, rec := range recordOf {
			bg, rules := tbl.RecordRowState(row)
			if !rules {
				t.Errorf("row %d has no rules view", row)
			}

			if !objc.Send[bool](bg, "isEqual:", band(rec&1)) {
				t.Errorf("row %d (record %d): background is not band %d", row, rec, rec&1)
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
				t.Errorf("row %d column %s ruled = %v, want %v", c.row, c.col, got, c.wantRuled)
			}
		}

		SetZebraRows(false)

		if bg, _ := tbl.RecordRowState(3); objc.Send[bool](bg, "isEqual:", band(1)) {
			t.Error("zebra off: record 1 still shows band 1")
		}

		SetZebraRows(true)

		if bg, _ := tbl.RecordRowState(3); !objc.Send[bool](bg, "isEqual:", band(1)) {
			t.Error("zebra back on: record 1 does not show band 1")
		}

		plain := NewTable(echoSrc{rows: 3}, TableOptions{})
		AddFilling(objc.Msg(win, "contentView"), plain.Scroll, 0)
		plain.SetColumns([]TableColumn{{ID: "a", Width: 100}})
		plain.Reload()

		if _, rules := plain.RecordRowState(0); rules {
			t.Error("a plain table's row has a rules view")
		}
	})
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
