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
// Each keeps one allocation of headroom over the measured 58 and 61.
const (
	textCellAllocs    = 59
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
			objc.WithPool(func() { textCell(o.View, CellText{Text: "42", Right: true}, false) })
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
