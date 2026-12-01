//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// The column-title menu: a header view subclass builds its menu for the
// column under the click (TableOptions.HeaderMenu), apart from the rows'
// context menu.

var (
	tableHeaders    objc.Registry[*Table] // header view → its table
	gridHeaderClass = objc.LazyClass("BQUIGridHeaderView", "NSTableHeaderView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "menuForEvent:", Fn: func(self objc.ID, _ objc.SEL, event objc.ID) objc.ID {
				defer enterDelegate()()

				t, ok := tableHeaders.Get(self)
				if !ok {
					return objc.Nil
				}

				return t.headerMenuFor(self, event)
			}},
		}
	})
)

// installHeaderMenu replaces the table's header view with one that shows
// the column-title menu, keeping the old one's frame.
func (t *Table) installHeaderMenu() {
	old := objc.Msg(t.View, "headerView")
	frame := MakeRect(0, 0, 100, 24)

	if old != objc.Nil {
		frame = objc.Send[Rect](old, "frame")
	}

	header := objc.Msg(objc.Msg(gridHeaderClass(), "alloc"), "initWithFrame:", frame)
	tableHeaders.Bind(header, t)
	objc.Msg(t.View, "setHeaderView:", header)
	objc.Release(header)

	t.headerMenu = objc.Own(t.View, newMenu(""))
}

// headerMenuFor fills the header menu for the column under event in the
// header view; nil (no menu) outside the columns or when the caller
// offers no items.
func (t *Table) headerMenuFor(header, event objc.ID) objc.ID {
	col := t.headerColumnAt(header, eventPoint(header, event))
	if col == "" {
		return objc.Nil
	}

	objc.Msg(t.headerMenu, "removeAllItems")

	items := t.opts.HeaderMenu(col)
	if len(items) == 0 {
		return objc.Nil
	}

	for _, it := range items {
		addItem(t.headerMenu, it)
	}

	return t.headerMenu
}

// headerColumnAt is the identifier of the column whose title is at p in
// the header view's coordinates ("" if none).
func (t *Table) headerColumnAt(header objc.ID, p Point) string {
	i := objc.Send[int64](header, "columnAtPoint:", p)
	if i < 0 {
		return ""
	}

	return t.columnID(objc.Msg(objc.Msg(t.View, "tableColumns"), "objectAtIndex:", uint64(i)))
}
