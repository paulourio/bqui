//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Values of NSUserInterfaceLayoutOrientation and NSLayoutAttribute used by
// the controls below.
const (
	orientationHorizontal = int64(0)
	attributeCenterY      = int64(10)
	attributeLeading      = int64(5)
)

// NewPlainWindow creates a titled, resizable window without a full-size
// content view, for a window with no toolbar (Settings). Like NewWindow it
// accepts SetKeyEquivalentHandler.
func NewPlainWindow(title string, frame Rect) objc.ID {
	style := WindowStyleTitled | WindowStyleClosable | WindowStyleMiniaturizable | WindowStyleResizable

	w := objc.Msg(objc.Msg(windowClass(), "alloc"),
		"initWithContentRect:styleMask:backing:defer:", frame, style, backingStoreBuffered, false)
	objc.Msg(w, "setTitle:", objc.String(title))
	objc.Msg(w, "setReleasedWhenClosed:", false)

	return w
}

// HStack lays out views in a row, centered vertically.
func HStack(spacing float64, views ...objc.ID) objc.ID {
	st := objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(views...))
	objc.Msg(st, "setOrientation:", orientationHorizontal)
	objc.Msg(st, "setSpacing:", spacing)
	objc.Msg(st, "setAlignment:", attributeCenterY)
	objc.Msg(st, "setDetachesHiddenViews:", true)
	UseAutoLayout(st)

	return st
}

// LeadingStack stacks views vertically, each aligned to the leading edge at
// its own width.
func LeadingStack(spacing float64, views ...objc.ID) objc.ID {
	st := objc.Msg(objc.Cls("NSStackView"), "stackViewWithViews:", objc.Array(views...))
	objc.Msg(st, "setOrientation:", vertical)
	objc.Msg(st, "setSpacing:", spacing)
	objc.Msg(st, "setAlignment:", attributeLeading)
	objc.Msg(st, "setDetachesHiddenViews:", true)
	UseAutoLayout(st)

	return st
}

// ViewList is a one-column, header-less table of arbitrary views with
// automatic row heights. AppKit asks only for the rows it shows, so a long
// list of complex views (the Settings rows) costs the visible rows' layout,
// not the whole list's. The views it is given must stay alive (the caller
// retains them): the table releases a row's view when it scrolls away.
type ViewList struct {
	Scroll, View objc.ID
	count        func() int
	view         func(row int) objc.ID
}

const (
	tableColumnAutoresizing      = uint64(1) // NSTableColumnAutoresizingMask
	tableUniformColumnAutoresize = uint64(1) // NSTableViewUniformColumnAutoresizingStyle
	tableSelectionNone           = int64(-1) // NSTableViewSelectionHighlightStyleNone
)

var (
	viewLists objc.Registry[*ViewList]

	viewListController = objc.LazyClass("BQUIViewListController", "NSObject",
		[]string{"NSTableViewDataSource", "NSTableViewDelegate"}, func() []objc.Method {
			return []objc.Method{
				{Sel: "numberOfRowsInTableView:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) int64 {
					defer enterDelegate()()

					if l, ok := viewLists.Get(self); ok {
						return int64(l.count())
					}

					return 0
				}},
				{Sel: "tableView:viewForTableColumn:row:", Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID, row int64) objc.ID {
					defer enterDelegate()()

					if l, ok := viewLists.Get(self); ok {
						if row < 0 || int(row) >= l.count() {
							return objc.Nil
						}

						return l.view(int(row))
					}

					return objc.Nil
				}},
				{Sel: "tableView:shouldSelectRow:", Fn: func(objc.ID, objc.SEL, objc.ID, int64) bool { return false }},
			}
		})
)

// viewListRowGap is the space between rows, in points: enough that one
// setting's description reads apart from the next setting's title.
const viewListRowGap = 16.0

// NewViewList creates the list; count and view answer AppKit's questions
// (main thread, inside its callbacks: they must not change the list).
func NewViewList(count func() int, view func(row int) objc.ID) *ViewList {
	l := &ViewList{count: count, view: view}
	l.View = objc.New("NSTableView")

	col := objc.Msg(objc.Msg(objc.Cls("NSTableColumn"), "alloc"), "initWithIdentifier:", objc.String("item"))
	objc.Msg(col, "setResizingMask:", tableColumnAutoresizing)
	objc.Msg(l.View, "addTableColumn:", col)
	objc.Release(col)

	objc.Msg(l.View, "setHeaderView:", objc.Nil)
	objc.Msg(l.View, "setStyle:", tableStylePlain)
	objc.Msg(l.View, "setColumnAutoresizingStyle:", tableUniformColumnAutoresize)
	objc.Msg(l.View, "setUsesAutomaticRowHeights:", true)
	objc.Msg(l.View, "setSelectionHighlightStyle:", tableSelectionNone)
	objc.Msg(l.View, "setIntercellSpacing:", objc.Size{Width: 0, Height: viewListRowGap})
	objc.Msg(l.View, "setBackgroundColor:", SystemColor("clearColor"))

	// The view keeps its controller (data source and delegate are weak).
	ctl := objc.Msg(objc.Msg(viewListController(), "alloc"), "init")
	viewLists.Bind(ctl, l)
	objc.Msg(l.View, "setDataSource:", ctl)
	objc.Msg(l.View, "setDelegate:", objc.Own(l.View, ctl))

	// The scroll view keeps the table view; the caller's view tree keeps
	// the scroll view (see NewOutline).
	l.Scroll = objc.Msg(objc.New("NSScrollView"), "autorelease")
	objc.Msg(l.Scroll, "setDocumentView:", l.View)
	objc.Release(l.View)
	objc.Msg(l.Scroll, "setHasVerticalScroller:", true)
	objc.Msg(l.Scroll, "setAutohidesScrollers:", true)
	objc.Msg(l.Scroll, "setDrawsBackground:", false)
	UseAutoLayout(l.Scroll)

	return l
}

// Reload asks for every row again, after the items changed.
func (l *ViewList) Reload() {
	checkReentrancy("view list reload")
	objc.Msg(l.View, "reloadData")
}

// RefreshHeights re-measures every row, after a row's content changed
// height (a shown error, more labels).
func (l *ViewList) RefreshHeights() {
	checkReentrancy("view list heights")

	n := objc.Send[int64](l.View, "numberOfRows")
	if n <= 0 {
		return
	}

	set := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", objc.Range{Location: 0, Length: uint64(n)})
	objc.Msg(l.View, "noteHeightOfRowsWithIndexesChanged:", set)
}

// ScrollToRow scrolls so that a row is at the top.
func (l *ViewList) ScrollToRow(row int) {
	r := objc.Send[Rect](l.View, "rectOfRow:", int64(row))
	ScrollDocumentTo(l.Scroll, Point{X: 0, Y: r.Origin.Y})
}

// ListCell wraps a view for a ViewList row: the table sizes the cell by its
// frame, and the view inside follows it with constraints and an inset.
func ListCell(content objc.ID, inset float64) objc.ID {
	cell := objc.New("NSView")
	UseAutoLayout(content)
	objc.Msg(cell, "addSubview:", content)
	Activate(
		Equal(Anchor(content, "leadingAnchor"), Anchor(cell, "leadingAnchor"), inset),
		LessOrEqual(Anchor(content, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -inset),
		Equal(Anchor(content, "widthAnchor"), Anchor(cell, "widthAnchor"), -2*inset),
		Equal(Anchor(content, "topAnchor"), Anchor(cell, "topAnchor"), 0),
		Equal(Anchor(content, "bottomAnchor"), Anchor(cell, "bottomAnchor"), 0),
	)

	return objc.Msg(cell, "autorelease")
}
