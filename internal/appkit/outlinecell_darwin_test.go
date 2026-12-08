//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// Outline cell preparation budgets, in Go allocations per cell, for the
// fixed-identifier cells the inspector and plan outlines show per row.
// Outside a delegate call the outline has no cell to reuse, so these
// include building a new cell; the identifier lookup itself costs none.
// Each keeps one allocation of headroom over the measured counts. The text
// budget grew from 59 to 66 when a non-wrapping label began lowering its
// horizontal compression resistance (so the Status column truncates rather
// than overflowing): objc.Msg sends that float argument by reflection, six
// allocations per new cell. Reused cells pay none of it.
const (
	textCellAllocs    = 66
	outlineCellAllocs = 62
)

func TestOutlineCellAllocs(t *testing.T) {
	skipInSafeMode(t)
	onMain(t, func() {
		o := NewOutline(&stubOutlineSrc{items: []uint64{1, 2}}, OutlineOptions{
			Columns: []Column{{ID: "key", Title: "Property", Width: 100}},
		})
		o.Reload(0)

		text := func() {
			objc.WithPool(func() { textCell(o.View, CellText{Text: "42", Right: true}, false, "") })
		}
		outline := func() {
			objc.WithPool(func() { o.outlineCell(o.View, OutlineCell{Title: "dataset_name"}) })
		}

		text()
		outline()

		if got := testing.AllocsPerRun(100, text); got > textCellAllocs {
			t.Errorf("textCell: %v allocs per cell, want <= %v", got, textCellAllocs)
		}

		if got := testing.AllocsPerRun(100, outline); got > outlineCellAllocs {
			t.Errorf("outlineCell: %v allocs per cell, want <= %v", got, outlineCellAllocs)
		}
	})
}

// TestTextCellSpans checks that spans color an outline text cell while
// keeping its text and line breaking; without spans the cell is plain.
func TestTextCellSpans(t *testing.T) {
	onMain(t, func() {
		o := NewOutline(&stubOutlineSrc{items: []uint64{1}}, OutlineOptions{
			Columns: []Column{{ID: "key", Title: "Property", Width: 100}},
		})

		red := SystemColor("systemRedColor")

		objc.WithPool(func() {
			cell := textCell(o.View, CellText{
				Spans: []Span{{Text: "SELECT", Color: red}, {Text: " 1"}},
				Text:  "SELECT 1", Mono: true, Wrap: true, CharWrap: true,
			}, false, "")
			tf := objc.Msg(cell, "textField")
			as := objc.Msg(tf, "attributedStringValue")

			if got := objc.GoString(objc.Msg(as, "string")); got != "SELECT 1" {
				t.Errorf("text %q, want %q", got, "SELECT 1")
			}

			color := objc.Msg(as, "attribute:atIndex:effectiveRange:", objc.String("NSColor"), uint64(0), objc.Nil)
			if !objc.Send[bool](color, "isEqual:", red) {
				t.Error("first span is not red")
			}

			style := objc.Msg(as, "attribute:atIndex:effectiveRange:", objc.String("NSParagraphStyle"), uint64(0), objc.Nil)
			if style == objc.Nil || objc.Send[uint64](style, "lineBreakMode") != lineBreakByCharWrapping {
				t.Error("spans lost the cell's character wrapping")
			}

			plain := textCell(o.View, CellText{Text: "plain"}, false, "")
			if got := objc.GoString(objc.Msg(objc.Msg(plain, "textField"), "stringValue")); got != "plain" {
				t.Errorf("plain cell text %q", got)
			}
		})
	})
}

func TestOutlineSelectionRowViewIdentifierAndSymbolCache(t *testing.T) {
	onMain(t, func() {
		o := NewOutline(&stubOutlineSrc{items: []uint64{1, 2}}, OutlineOptions{
			PersistentSelection: true,
		})
		ctl := objc.Msg(o.View, "delegate")

		objc.WithPool(func() {
			rv := outlineRowView(ctl, 0, o.View, objc.Number(1))
			if rv == objc.Nil {
				t.Fatal("outlineRowView returned nil for PersistentSelection outline")
			}

			if got := objc.GoString(objc.Msg(rv, "identifier")); got != selectionRowViewID {
				t.Errorf("row view identifier = %q, want %q", got, selectionRowViewID)
			}

			a := SymbolImage("folder", "")
			b := SymbolImage("folder", "")
			if a == objc.Nil || a != b {
				t.Errorf("SymbolImage empty-description cache returned %v and %v, want identical non-nil ID", a, b)
			}
		})
	})
}
