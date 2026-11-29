//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// Values of NSControlStateValue, NSUserInterfaceLayoutOrientation and
// NSLayoutAttribute used by the controls below.
const (
	stateOn               = int64(1)
	stateOff              = int64(0)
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

// windowHandlers are the Go side of a window delegate.
type windowHandlers struct {
	shouldClose func() bool
	willClose   func()
}

var (
	closeHandlers objc.Registry[windowHandlers]

	windowDelegateClass = objc.LazyClass("BQUIWindowCloseDelegate", "NSObject", []string{"NSWindowDelegate"},
		func() []objc.Method {
			return []objc.Method{
				{Sel: "windowShouldClose:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) bool {
					h, ok := closeHandlers.Get(self)

					return !ok || h.shouldClose == nil || h.shouldClose()
				}},
				{Sel: "windowWillClose:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
					if h, ok := closeHandlers.Get(self); ok && h.willClose != nil {
						h.willClose()
					}
				}},
			}
		})
)

// SetWindowHandlers makes a window ask shouldClose before it closes (false
// keeps it open) and run willClose as it closes; either may be nil. The
// window does not retain its delegate; this one lives with the app, so set
// it once per window.
func SetWindowHandlers(window objc.ID, shouldClose func() bool, willClose func()) {
	d := objc.Msg(objc.Msg(windowDelegateClass(), "alloc"), "init")
	closeHandlers.Put(d, windowHandlers{shouldClose: shouldClose, willClose: willClose})
	objc.Msg(window, "setDelegate:", d)
}

// Checkbox creates a check box that calls fn with its new state.
func Checkbox(title string, fn func(on bool)) objc.ID {
	return objc.Msg(objc.Cls("NSButton"), "checkboxWithTitle:target:action:", objc.String(title),
		objc.NewTarget(func(sender objc.ID) { fn(objc.Send[int64](sender, "state") == stateOn) }),
		objc.Sel(objc.ActionSelector))
}

// SetChecked sets a check box's state without calling its action.
func SetChecked(box objc.ID, on bool) {
	state := stateOff
	if on {
		state = stateOn
	}

	objc.Msg(box, "setState:", state)
}

// PopUp creates a pop-up button listing items that calls fn with the index
// the user picks.
func PopUp(items []string, fn func(index int)) objc.ID {
	p := objc.Msg(objc.Msg(objc.Cls("NSPopUpButton"), "alloc"), "initWithFrame:pullsDown:", MakeRect(0, 0, 160, 24), false)
	SetPopUpItems(p, items)
	objc.Msg(p, "setTarget:", objc.NewTarget(func(sender objc.ID) {
		fn(int(objc.Send[int64](sender, "indexOfSelectedItem")))
	}))
	objc.Msg(p, "setAction:", objc.Sel(objc.ActionSelector))
	UseAutoLayout(p)

	return p
}

// SetPopUpItems replaces a pop-up button's items.
func SetPopUpItems(p objc.ID, items []string) {
	objc.Msg(p, "removeAllItems")

	for _, it := range items {
		objc.Msg(p, "addItemWithTitle:", objc.String(it))
	}
}

// SelectPopUp selects an item without calling the action.
func SelectPopUp(p objc.ID, index int) { objc.Msg(p, "selectItemAtIndex:", int64(index)) }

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
						return l.view(int(row))
					}

					return objc.Nil
				}},
				{Sel: "tableView:shouldSelectRow:", Fn: func(objc.ID, objc.SEL, objc.ID, int64) bool { return false }},
			}
		})
)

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
	objc.Msg(l.View, "setIntercellSpacing:", objc.Size{Width: 0, Height: 8})
	objc.Msg(l.View, "setBackgroundColor:", SystemColor("clearColor"))

	ctl := objc.Msg(objc.Msg(viewListController(), "alloc"), "init")
	viewLists.Put(ctl, l)
	objc.Msg(l.View, "setDataSource:", ctl)
	objc.Msg(l.View, "setDelegate:", ctl)

	l.Scroll = objc.New("NSScrollView")
	objc.Msg(l.Scroll, "setDocumentView:", l.View)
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

	return cell
}
