//go:build darwin

package smoke

import "github.com/paulourio/bqui/internal/objc"

// cellAfterLayout returns the cell view at col, row of a table or outline
// view, made if needed, after laying the view out. A reload of the rows on
// screen (a font, size, format or data change) fills their cells at the
// view's next layout (appkit Table.finishReload), which runs before every
// draw; a check that reads a cell with no layout in between sees the old
// one. TestTableFontReloadShowsAfterLayout pins that order.
func cellAfterLayout(view objc.ID, col, row int64) objc.ID {
	objc.Msg(view, "layoutSubtreeIfNeeded")

	return objc.Msg(view, "viewAtColumn:row:makeIfNecessary:", col, row, true)
}
