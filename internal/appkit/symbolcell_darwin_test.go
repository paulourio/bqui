//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// symbolSrc shows a symbol in column "state" on rows where row%2 == flip,
// and text elsewhere.
type symbolSrc struct{ flip *int }

func (symbolSrc) NumberOfRows() int     { return 4 }
func (symbolSrc) RowSeparator(int) bool { return false }
func (s symbolSrc) CellText(row int, column string) CellText {
	if column == "state" && row%2 == *s.flip {
		return CellText{Symbol: "checkmark.circle", ToolTip: "done"}
	}

	return CellText{Text: column}
}

// TestTableSymbolCells checks that symbol cells show their image and
// tooltip, and that text and symbol cells never take each other's place
// when rows swap kinds on reload.
func TestTableSymbolCells(t *testing.T) {
	onMain(t, func() {
		flip := 0
		tbl := NewTable(symbolSrc{flip: &flip}, TableOptions{})
		win := NewWindow("table-symbol-cells", MakeRect(0, 0, 400, 300))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{{ID: "state", Width: 24}, {ID: "text", Width: 80}})

		for _, f := range []int{0, 1} {
			flip = f
			tbl.Reload()

			for row := range 4 {
				cell := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", int64(0), int64(row), true)
				id := objc.GoString(objc.Msg(cell, "identifier"))

				if row%2 == f {
					img := objc.Msg(objc.Msg(cell, "imageView"), "image")
					if id != symbolCellID || img == objc.Nil {
						t.Errorf("flip %d row %d: cell %q with image %v, want a symbol cell with an image", f, row, id, img != objc.Nil)
					}

					if tip := objc.GoString(objc.Msg(cell, "toolTip")); tip != "done" {
						t.Errorf("flip %d row %d: tooltip %q, want %q", f, row, tip, "done")
					}

					continue
				}

				text := objc.GoString(objc.Msg(objc.Msg(cell, "textField"), "stringValue"))
				if id != gridCellID || text != "state" {
					t.Errorf("flip %d row %d: cell %q with text %q, want a grid cell with %q", f, row, id, text, "state")
				}
			}
		}
	})
}
