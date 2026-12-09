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

// RefreshRow re-measures one row whose content changed height. The other
// rows keep their heights, so the list does not shift under the pointer the
// way a full RefreshHeights or Reload does.
func (l *ViewList) RefreshRow(row int) {
	checkReentrancy("view list row height")

	if row < 0 || row >= l.count() {
		return
	}

	set := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndex:", uint64(row))
	objc.Msg(l.View, "noteHeightOfRowsWithIndexesChanged:", set)
}

// RowTop is the top edge of a row, in the document's coordinates.
func (l *ViewList) RowTop(row int) float64 {
	return objc.Send[Rect](l.View, "rectOfRow:", int64(row)).Origin.Y
}

// Visible is the part of the document the list shows, in the document's
// coordinates.
func (l *ViewList) Visible() Rect {
	return objc.Send[Rect](l.Scroll, "documentVisibleRect")
}

// DocumentHeight is the height of the whole list.
func (l *ViewList) DocumentHeight() float64 {
	return ViewBounds(objc.Msg(l.Scroll, "documentView")).Size.Height
}

// OnScroll calls fn whenever the list scrolls, with the scroll view's clip
// view posting its bounds changes. fn runs on the main thread.
func (l *ViewList) OnScroll(fn func()) {
	clip := objc.Msg(l.Scroll, "contentView")
	objc.Msg(clip, "setPostsBoundsChangedNotifications:", true)

	t := objc.NewTarget(func(objc.ID) { fn() })
	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	objc.Msg(center, "addObserver:selector:name:object:", t, objc.Sel(objc.ActionSelector),
		objc.String("NSViewBoundsDidChangeNotification"), clip)
	objc.Own(clip, t)
}

// SetLinkEmphasis makes a sidebar link's title semibold (on) or regular, at
// its current size.
func SetLinkEmphasis(button objc.ID, on bool) {
	size := 13.0
	if f := objc.Msg(button, "font"); f != objc.Nil {
		size = objc.Send[float64](f, "pointSize")
	}

	weight := 0.0
	if on {
		weight = 0.3 // NSFontWeightSemibold
	}

	objc.Msg(button, "setFont:", objc.Msg(objc.Cls("NSFont"), "systemFontOfSize:weight:", size, weight))
}

// Offset is how far the list is scrolled, in points from its top.
func (l *ViewList) Offset() float64 {
	return ViewBounds(objc.Msg(l.Scroll, "contentView")).Origin.Y
}

// ScrollTo scrolls the list to an offset from Offset (clamped by the scroll
// view).
func (l *ViewList) ScrollTo(y float64) {
	// After a reload the document's size is settled on layout; an offset set
	// before that is clamped to the size the list had before.
	objc.Msg(l.Scroll, "layoutSubtreeIfNeeded")
	ScrollDocumentTo(l.Scroll, Point{X: 0, Y: y})
}

// ScrollToRow scrolls so that a row is at the top. AppKit estimates the
// height of rows it has not drawn yet and measures a row only when it is
// shown, so the rows above the target are shown in turn first; otherwise
// the offset lands short of the row.
func (l *ViewList) ScrollToRow(row int) {
	for i := range row {
		objc.Msg(l.View, "scrollRowToVisible:", int64(i))
	}

	r := objc.Send[Rect](l.View, "rectOfRow:", int64(row))
	ScrollDocumentTo(l.Scroll, Point{X: 0, Y: r.Origin.Y})
}

// Reveal classes are NSControl subclasses that scroll themselves into view
// when they take the keyboard, so Tab through a long list follows the focus.
// The override only adds that scroll; everything else is the superclass's.
var (
	revealFieldClass  = revealingClass("NSTextField")
	revealPopUpClass  = revealingClass("NSPopUpButton")
	revealButtonClass = revealingClass("NSButton")
)

func revealingClass(super string) func() objc.ID {
	return objc.LazyClass("BQUIReveal"+super, super, nil, func() []objc.Method {
		return []objc.Method{
			{Sel: "becomeFirstResponder", Fn: func(self objc.ID, cmd objc.SEL) bool {
				ok := objc.SendSuperOf[bool](self, objc.Cls(super), cmd)
				if ok {
					objc.Msg(self, "scrollRectToVisible:", objc.Send[Rect](self, "bounds"))
				}

				return ok
			}},
		}
	})
}

// RevealTextField is a TextField that scrolls into view when it takes focus.
func RevealTextField(placeholder string, width float64) objc.ID {
	return textField(revealFieldClass(), placeholder, width)
}

// RevealPopUp is a PopUp that scrolls into view when it takes focus.
func RevealPopUp(titles []string, selected int, onChange func(index int)) objc.ID {
	return newPopUp(revealPopUpClass(), titles, selected, onChange)
}

// RevealCheckbox is a Checkbox that scrolls into view when it takes focus.
func RevealCheckbox(title string, on bool, onChange func(on bool)) objc.ID {
	return checkbox(revealButtonClass(), title, on, onChange)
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
