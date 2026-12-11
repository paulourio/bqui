//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Header view subclass for column-title context menus (TableOptions.HeaderMenu)
// and double-clicking a column divider to auto-fit the column on its left
// (Tables with AutoFit and Outlines wired via SetOnHeaderDividerDoubleClick).

const (
	// dividerHitSlop is how close to a column's right edge a double-click must
	// land (in header view points) to auto-fit that column.
	dividerHitSlop = 5.0
	// columnResizeUserMask is NSTableColumnUserResizingMask.
	columnResizeUserMask uint64 = 1 << 1
	// columnResizeAutoMask is NSTableColumnAutoresizingMask.
	columnResizeAutoMask uint64 = 1
)

type headerHooks struct {
	view           objc.ID
	menuFor        func(header, event objc.ID) objc.ID
	onDividerClick func(colID string)
}

var (
	tableHeaders    objc.Registry[headerHooks] // header view → its table/outline hooks
	gridHeaderClass = objc.LazyClass("BQUIGridHeaderView", "NSTableHeaderView", nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "menuForEvent:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) objc.ID {
				defer enterDelegate()()

				if h, ok := tableHeaders.Get(self); ok && h.menuFor != nil {
					return h.menuFor(self, event)
				}

				return objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableHeaderView"), cmd, event)
			}},
			{Sel: "mouseDown:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) objc.ID {
				if h, ok := tableHeaders.Get(self); ok && h.onDividerClick != nil &&
					objc.Send[int64](event, "clickCount") == 2 {
					if colID := dividerColumnAt(self, h.view, eventPoint(self, event)); colID != "" {
						h.onDividerClick(colID)

						return objc.Nil
					}
				}

				objc.SendSuperOf[objc.ID](self, objc.Cls("NSTableHeaderView"), cmd, event)

				return objc.Nil
			}},
		}
	})
)

// installHeaderView replaces tableView's header view with BQUIGridHeaderView
// wired to hooks, keeping the existing header's frame. Returns false when
// tableView has no header view.
func installHeaderView(tableView objc.ID, hooks headerHooks) bool {
	old := objc.Msg(tableView, "headerView")
	if old == objc.Nil {
		return false
	}

	frame := objc.Send[Rect](old, "frame")
	header := objc.Msg(objc.Msg(gridHeaderClass(), "alloc"), "initWithFrame:", frame)
	tableHeaders.Bind(header, hooks)
	objc.Msg(tableView, "setHeaderView:", header)
	objc.Release(header)

	return true
}

// installHeader replaces the table's header view with one that handles the
// column-title menu and/or double-click divider auto-fit.
func (t *Table) installHeader() {
	hooks := headerHooks{view: t.View}
	if t.opts.HeaderMenu != nil {
		t.headerMenu = objc.Own(t.View, newMenu(""))
		hooks.menuFor = t.headerMenuFor
	}

	if t.opts.AutoFit {
		hooks.onDividerClick = t.FitColumn
	}

	old := objc.Msg(t.View, "headerView")
	frame := MakeRect(0, 0, 100, 24)
	if old != objc.Nil {
		frame = objc.Send[Rect](old, "frame")
	}

	header := objc.Msg(objc.Msg(gridHeaderClass(), "alloc"), "initWithFrame:", frame)
	tableHeaders.Bind(header, hooks)
	objc.Msg(t.View, "setHeaderView:", header)
	objc.Release(header)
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

// HeaderRect returns the visible rectangle of column id's header within the
// table's header view, along with the header view itself.
func (t *Table) HeaderRect(colID string) (Rect, objc.ID, bool) {
	header := objc.Msg(t.View, "headerView")
	if header == objc.Nil {
		return Rect{}, objc.Nil, false
	}

	i := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(colID))
	if i < 0 {
		return Rect{}, objc.Nil, false
	}

	r := objc.Send[Rect](header, "headerRectOfColumn:", i)
	vis := objc.Send[Rect](header, "visibleRect")
	if vis.Size.Width <= 0 || vis.Size.Height <= 0 {
		return r, header, true
	}

	x0 := max(r.Origin.X, vis.Origin.X)
	x1 := min(r.Origin.X+r.Size.Width, vis.Origin.X+vis.Size.Width)
	if x1 <= x0 {
		// Column scrolled horizontally offscreen: clamp to the nearest visible edge.
		if r.Origin.X < vis.Origin.X {
			x0 = vis.Origin.X
		} else {
			x0 = vis.Origin.X + vis.Size.Width - 1
		}

		x1 = x0 + 1
	}

	return MakeRect(x0, vis.Origin.Y, x1-x0, vis.Size.Height), header, true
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

// dividerColumnAt returns the identifier of the user-resizable visible column
// whose right edge is within dividerHitSlop of p in header view coordinates
// ("" if none).
func dividerColumnAt(header, tableView objc.ID, p Point) string {
	b := ViewBounds(header)
	if p.Y < b.Origin.Y || p.Y > b.Origin.Y+b.Size.Height {
		return ""
	}

	all := objc.Msg(tableView, "tableColumns")
	n := objc.Send[uint64](all, "count")

	edges := make([]DividerEdge, 0, n)
	ids := make([]string, 0, n)

	for i := range n {
		col := objc.Msg(all, "objectAtIndex:", i)
		if objc.Send[bool](col, "isHidden") {
			continue
		}

		r := objc.Send[Rect](header, "headerRectOfColumn:", int64(i))
		mask := objc.Send[uint64](col, "resizingMask")

		edges = append(edges, DividerEdge{
			Right:     r.Origin.X + r.Size.Width,
			Resizable: mask&columnResizeUserMask != 0,
		})
		ids = append(ids, objc.GoString(objc.Msg(col, "identifier")))
	}

	idx := DividerColumnAt(p.X, edges, dividerHitSlop)
	if idx < 0 {
		return ""
	}

	return ids[idx]
}
