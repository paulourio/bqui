//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Sortable column titles: a click on a sortable title reaches
// TableOptions.OnHeaderClick, and SetSortIndicators draws ▲/▼ in titles.
// The indicators are set by hand, not through sortDescriptorPrototype:
// a query's own order can mark several columns at once, and AppKit's
// descriptors only cycle ▲/▼ on one.

// SortDir is a title's sort indicator.
type SortDir uint8

// Sort directions.
const (
	SortNone SortDir = iota
	SortAscending
	SortDescending
)

// SetColumnSortable makes a column's title answer clicks (OnHeaderClick)
// or ignore them.
func (t *Table) SetColumnSortable(id string, on bool) {
	if i, ok := t.colIndex[id]; ok {
		t.cols[i].Sortable = on
	}
}

// columnSortable reports whether clicks on id's title reach OnHeaderClick.
func (t *Table) columnSortable(id string) bool {
	i, ok := t.colIndex[id]

	return ok && t.cols[i].Sortable
}

// headerClicked handles tableView:didClickTableColumn: (AppKit does not
// send it after a drag or a resize).
func (t *Table) headerClicked(col objc.ID) {
	if t.opts.OnHeaderClick == nil {
		return
	}

	if id := t.columnID(col); t.columnSortable(id) {
		t.later(func() { t.opts.OnHeaderClick(id) })
	}
}

// SetSortIndicators shows dirs' ▲/▼ in the titles (no entry: none) and
// highlights the primary column's title ("" for none).
func (t *Table) SetSortIndicators(dirs map[string]SortDir, primary string) {
	up := objc.Msg(objc.Cls("NSImage"), "imageNamed:", objc.String("NSAscendingSortIndicator"))
	down := objc.Msg(objc.Cls("NSImage"), "imageNamed:", objc.String("NSDescendingSortIndicator"))

	for id, col := range t.colByID {
		img := objc.Nil

		switch dirs[id] {
		case SortAscending:
			img = up
		case SortDescending:
			img = down
		case SortNone:
		}

		if objc.Msg(t.View, "indicatorImageInTableColumn:", col) != img {
			objc.Msg(t.View, "setIndicatorImage:inTableColumn:", img, col)
		}
	}

	objc.Msg(t.View, "setHighlightedTableColumn:", t.colByID[primary]) // nil when primary is ""
}

// SortIndicator reads column id's indicator (tests and smoke checks).
func (t *Table) SortIndicator(id string) SortDir {
	col, ok := t.colByID[id]
	if !ok {
		return SortNone
	}

	img := objc.Msg(t.View, "indicatorImageInTableColumn:", col)

	switch img {
	case objc.Nil:
		return SortNone
	case objc.Msg(objc.Cls("NSImage"), "imageNamed:", objc.String("NSAscendingSortIndicator")):
		return SortAscending
	default:
		return SortDescending
	}
}

// ClickHeader sends column id's title click as AppKit does after a
// mouse-up on it (tests and smoke checks).
func (t *Table) ClickHeader(id string) {
	if col, ok := t.colByID[id]; ok {
		objc.Msg(objc.Msg(t.View, "delegate"), "tableView:didClickTableColumn:", t.View, col)
	}
}
