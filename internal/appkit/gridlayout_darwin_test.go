//go:build darwin

package appkit

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// cellsSrc serves one column of fixed cells.
type cellsSrc struct{ cells []CellText }

func (s cellsSrc) NumberOfRows() int                   { return len(s.cells) }
func (s cellsSrc) CellText(row int, _ string) CellText { return s.cells[row] }
func (cellsSrc) RowSeparator(int) bool                 { return false }

// autoLayoutCellFrame lays out c in a cell built as grid cells were before
// frame layout (three constraints: both insets and the vertical center) and
// returns the text field's frame.
func autoLayoutCellFrame(parent objc.ID, frame Rect, c CellText) Rect {
	cell := objc.Msg(objc.Msg(objc.Cls("NSTableCellView"), "alloc"), "initWithFrame:", frame)
	defer objc.Release(cell)

	tf := Label("", 0)
	objc.Msg(tf, "setSelectable:", false)
	objc.Msg(tf, "setUsesSingleLineMode:", true)
	objc.Msg(tf, "setMaximumNumberOfLines:", int64(1))
	UseAutoLayout(tf)
	objc.Msg(cell, "addSubview:", tf)
	objc.Msg(cell, "setTextField:", tf)
	Activate(
		Equal(Anchor(tf, "leadingAnchor"), Anchor(cell, "leadingAnchor"), 2),
		Equal(Anchor(tf, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -2),
		Equal(Anchor(tf, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0),
	)

	regular, italic, mono := gridFonts()

	font := regular

	switch {
	case c.Italic:
		font = italic
	case c.Mono:
		font = mono
	}

	objc.Msg(tf, "setFont:", font)
	SetString(tf, c.Text)

	if c.Right {
		objc.Msg(tf, "setAlignment:", TextAlignmentRight)
	}

	objc.Msg(parent, "addSubview:", cell)
	objc.Msg(cell, "layoutSubtreeIfNeeded")
	r := objc.Send[Rect](tf, "frame")
	objc.Msg(cell, "removeFromSuperview")

	return r
}

// layoutConstraints returns the descriptions of v's constraints other than
// the ones AppKit makes from frames: autoresizing-mask translations and the
// table's encapsulated cell size. Content-size constraints, which make the
// layout pass re-measure text, are among those returned.
func layoutConstraints(v objc.ID) []string {
	var out []string

	for _, c := range objc.ArrayItems(objc.Msg(v, "constraints")) {
		class := objc.GoString(objc.Msg(objc.Msg(c, "class"), "description"))
		id := objc.GoString(objc.Msg(c, "identifier"))

		if class == "NSAutoresizingMaskLayoutConstraint" || strings.HasPrefix(id, "NSView-Encapsulated-Layout-") {
			continue
		}

		out = append(out, objc.GoString(objc.Msg(c, "description")))
	}

	return out
}

// TestGridCellFramesMatchAutoLayout checks that frame-laid-out grid cells
// place their text exactly where the former constraints did, for every grid
// font size and font, both alignments and non-ASCII text, and that cells
// carry only the constraints AppKit derives from frames (no content-size
// ones), so a string change leaves nothing for the layout pass to update.
func TestGridCellFramesMatchAutoLayout(t *testing.T) {
	onMain(t, func() {
		orig := GridFontSize()
		defer SetGridFontSize(orig)

		win := NewWindow("grid-frames", MakeRect(0, 0, 600, 400))
		defer objc.Msg(win, "close")

		content := objc.Msg(win, "contentView")

		if objc.Send[bool](win, "autorecalculatesKeyViewLoop") {
			t.Error("window recalculates its key-view loop; bqui never enables it")
		}

		texts := []string{"plain ASCII 123", "日本語のテキスト", "emoji 😀🎉 mix", "é combining ä"}
		kinds := []struct {
			name string
			cell CellText
		}{
			{"regular", CellText{}},
			{"italic", CellText{Italic: true, Secondary: true}},
			{"mono", CellText{Mono: true}},
		}

		failures := 0

		for size := 10.0; size <= 20; size++ {
			SetGridFontSize(size)

			rowH := max(22, size+10)

			for _, kind := range kinds {
				for _, right := range []bool{false, true} {
					var cells []CellText

					for _, text := range texts {
						c := kind.cell
						c.Text, c.Right = text, right
						cells = append(cells, c)
					}

					tbl := NewTable(cellsSrc{cells: cells}, TableOptions{RowHeight: rowH})
					AddFilling(content, tbl.Scroll, 0)
					tbl.SetColumns([]TableColumn{{ID: "c", Width: 240}})
					tbl.Reload()
					objc.Msg(content, "layoutSubtreeIfNeeded")

					for row, c := range cells {
						name := fmt.Sprintf("size %v %s right=%v %q", size, kind.name, right, c.Text)

						cv := objc.Msg(tbl.View, "viewAtColumn:row:makeIfNecessary:", int64(0), int64(row), true)
						tf := objc.Msg(cv, "textField")
						got := objc.Send[Rect](tf, "frame")
						want := autoLayoutCellFrame(content, objc.Send[Rect](cv, "frame"), c)

						if got != want && failures < 20 {
							failures++
							t.Errorf("%s: text frame = %+v, want %+v", name, got, want)
						}

						if n, m := layoutConstraints(cv), layoutConstraints(tf); (len(n) != 0 || len(m) != 0) && failures < 20 {
							failures++
							t.Errorf("%s: layout constraints on cell %v, text field %v, want none", name, n, m)
						}

						if v := objc.GoString(objc.Msg(tf, "accessibilityValue")); v != c.Text && failures < 20 {
							failures++
							t.Errorf("%s: accessibility value %q", name, v)
						}

						// A string change must leave no constraints to update.
						tbl.fillGridCell(cv, false, CellText{Text: c.Text + " changed", Mono: c.Mono, Italic: c.Italic, Right: c.Right})

						if objc.Send[bool](tf, "needsUpdateConstraints") && failures < 20 {
							failures++
							t.Errorf("%s: text field needs a constraint update after a string change", name)
						}
					}

					objc.Msg(tbl.Scroll, "removeFromSuperview")
				}
			}
		}
	})
}
