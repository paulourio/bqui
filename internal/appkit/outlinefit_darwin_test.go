//go:build darwin

package appkit

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// An outline records the columns the user resizes under the same rule.
func TestOutlineKeepsUserSizes(t *testing.T) {
	onMain(t, func() {
		o := NewOutline(&stubOutlineSrc{}, OutlineOptions{Columns: []Column{{ID: "a", Title: "A"}, {ID: "b", Title: "B"}}})
		cols := objc.Msg(o.View, "tableColumns")
		colA, colB := objc.Msg(cols, "objectAtIndex:", uint64(0)), objc.Msg(cols, "objectAtIndex:", uint64(1))

		o.SetColumnWidth("a", 90)
		o.noteColumnResized(colB, -1)
		o.noteColumnResized(colB, 0)

		_, a := o.UserWidth("a")
		_, b := o.UserWidth("b")

		if a || b {
			t.Errorf("resizes the user did not make: a %v, b %v", a, b)
		}

		o.noteColumnResized(colA, 0)

		if w, ok := o.UserWidth("a"); !ok || w != 90 {
			t.Errorf("a drag of a recorded %v (%v), want 90", w, ok)
		}

		o.ResetUserSizes()

		if _, ok := o.UserWidth("a"); ok {
			t.Error("ResetUserSizes kept a")
		}
	})
}

// manyRowsSrc is a flat outline of n rows, one of them wide.
type manyRowsSrc struct{ n, wide int }

func (s *manyRowsSrc) Children(parent uint64) []uint64 {
	if parent != 0 {
		return nil
	}

	items := make([]uint64, s.n)
	for i := range items {
		items[i] = uint64(i + 1)
	}

	return items
}

func (*manyRowsSrc) Expandable(uint64) bool { return false }

func (s *manyRowsSrc) Cell(item uint64) OutlineCell {
	if int(item) == s.wide+1 {
		return OutlineCell{Title: strings.Repeat("W", 40)}
	}

	return OutlineCell{Title: "x"}
}

// ContentWidths measures the first 1,000 rows only: a wide row past them
// does not widen the column; the control just under the bound does.
func TestOutlineContentWidthsRowBound(t *testing.T) {
	onMain(t, func() {
		width := func(wide int) float64 {
			o := NewOutline(&manyRowsSrc{n: 1500, wide: wide}, OutlineOptions{Columns: []Column{{ID: "main", Title: "Name"}}})
			o.Reload(0)

			return o.ContentWidths()["main"]
		}

		under, past := width(maxFitRows-1), width(1200)
		if past >= under {
			t.Errorf("wide row 1200 widened the column to %.0f (row %d: %.0f)", past, maxFitRows-1, under)
		}
	})
}

type colCountingSrc struct {
	manyRowsSrc
	calls map[string]int
}

func (s *colCountingSrc) CellText(_ uint64, col string) CellText {
	s.calls[col]++

	return CellText{Text: strings.Repeat("Z", 80)}
}

func TestOutlineContentWidthsSkipColumn(t *testing.T) {
	onMain(t, func() {
		src := &colCountingSrc{calls: make(map[string]int)}
		src.n = 10
		o := NewOutline(src, OutlineOptions{
			Columns: []Column{
				{ID: "key", Title: "Key"},
				{ID: "val", Title: "Value"},
			},
		})
		o.Reload(0)

		w := o.ContentWidths("val")
		if _, ok := w["val"]; !ok {
			t.Fatal("skipped column missing from ContentWidths map")
		}

		if src.calls["val"] != 0 {
			t.Errorf("CellText called %d times for skipped column val, want 0", src.calls["val"])
		}

		full := o.ContentWidths()
		if src.calls["val"] != 10 {
			t.Errorf("CellText called %d times for unskipped val, want 10", src.calls["val"])
		}

		if full["val"] <= w["val"] {
			t.Errorf("unskipped val width %.0f not wider than header-only skipped width %.0f", full["val"], w["val"])
		}
	})
}

// textsSrc shows texts[i] in column "val" of row i.
type textsSrc struct {
	manyRowsSrc
	texts []string
	cell  CellText
}

func (s *textsSrc) CellText(item uint64, col string) CellText {
	if col != "val" {
		return CellText{}
	}

	c := s.cell
	c.Text = s.texts[item-1]

	return c
}

// CellTextWidths measures texts as ContentWidths measures the cells
// showing them.
func TestOutlineCellTextWidths(t *testing.T) {
	onMain(t, func() {
		texts := []string{"850 ms", "1,000 failed", "100h0m0s", ""}
		cell := CellText{Secondary: true, Right: true}
		src := &textsSrc{texts: texts, cell: cell}
		src.n, src.wide = len(texts), -1
		o := NewOutline(src, OutlineOptions{Columns: []Column{{ID: "key", Title: "K"}, {ID: "val"}}})
		o.Reload(0)

		want := o.ContentWidths()["val"]
		widths := o.CellTextWidths(texts, cell)

		if got := slices.Max(widths); got != want || got <= 0 || len(widths) != len(texts) {
			t.Errorf("CellTextWidths = %v, ContentWidths = %v", widths, want)
		}

		if widths[3] != 0 {
			t.Errorf("CellTextWidths of an empty text = %v, want 0", widths[3])
		}
	})
}
