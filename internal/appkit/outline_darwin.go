//go:build darwin

package appkit

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// OutlineSource feeds an NSOutlineView from Go. Items are identified by
// non-zero uint64 handles (0 is the invisible root). Handles must stay below
// 2^55 so their NSNumber boxes are tagged pointers (identity-stable and free
// of lifetime management).
type OutlineSource interface {
	Children(parent uint64) []uint64
	Expandable(item uint64) bool
	Cell(item uint64) OutlineCell
}

// ColumnSource supplies text for columns other than the outline column.
type ColumnSource interface {
	CellText(item uint64, column string) CellText
}

// OutlineCell is the content of the outline (first) column.
type OutlineCell struct {
	Title     string
	Symbol    string // SF Symbol name, optional
	ToolTip   string
	Group     bool // source-list section header
	Secondary bool // dimmed text (placeholders)
	Wrap      bool // multi-line wrapping (needs OutlineOptions.AutomaticRowHeights)
	CharWrap  bool // character-wrap unbroken tokens when Wrap is true
	Italic    bool // the title in italics (a draft not saved yet)
}

// CellText is the content of a plain text column.
type CellText struct {
	Text      string
	Secondary bool
	Mono      bool
	Wrap      bool // multi-line (needs OutlineOptions.AutomaticRowHeights)
	CharWrap  bool // character-wrap unbroken tokens when Wrap is true
	Italic    bool // grid cells (NULL); outline cells with Data
	Right     bool // right-aligned (numbers)
	// Data marks query data in an outline cell: drawn in the outline's data
	// family (Outline.SetDataFamily) when it has one, else as Mono says.
	Data bool
	// Fill, if set, colours the cell's background (grid cells); a selected
	// row hides it under the selection highlight.
	Fill objc.ID
	// Pill, if set, draws Text inside a rounded tinted badge with Pill as
	// the fill colour and Color as the text colour (table cells). On an
	// emphasized selected row it switches to translucent white over the
	// selection highlight.
	Pill objc.ID
	// Badge, if non-empty, draws a leading rounded tinted pill with Badge
	// before Text in a table cell, using BadgeFill as the pill fill colour
	// and BadgeColor as the pill text colour. On an emphasized selected row
	// the pill switches to translucent white over the selection highlight.
	Badge      string
	BadgeFill  objc.ID
	BadgeColor objc.ID
	// Align, unless AlignAuto, overrides Right (grid cells).
	Align CellAlign
	// TrailingPad adds extra trailing inset in points to a right-aligned
	// grid cell so decimal points line up vertically.
	TrailingPad float64
	ToolTip     string
	// Color overrides the text color (grid cells; nil = system colors).
	Color objc.ID
	// Spans, if set, replace Text with colored runs (grid cells).
	Spans []Span
	// Symbol, if set, shows this SF Symbols image centered in place of
	// Text (table state columns), tinted like Text, with ToolTip on hover.
	Symbol string
	// Buttons, if set, are icon buttons at the cell's trailing edge, on
	// its first line (outline cells).
	Buttons []CellButton
	// Body shows long wrapped text (an SQL body) in a read-only text view
	// sized by the outline, not in a text field AppKit measures
	// (outline_body_darwin.go). It needs OutlineOptions.AutomaticRowHeights
	// and a column other than the outline column; Buttons are ignored.
	Body bool
}

// CellButton is an icon button beside a cell's text.
type CellButton struct {
	Icon Icon
	Tip  string // tooltip and accessibility name
	Run  func()
}

// Span is a run of colored text (nil Color = label color).
type Span struct {
	Text  string
	Color objc.ID
	// Bold draws the run in the bold version of the cell's font (table
	// and grid cells).
	Bold bool
	// Background, ToolTip and Link apply in body cells only (CellText.Body);
	// grid and text cells ignore them. Background tints the run, ToolTip
	// shows on hover over it, and a click on a run with a Link calls
	// OutlineOptions.OnLink.
	Background objc.ID
	ToolTip    string
	Link       string
}

// Column describes one outline column. The first column is the outline
// (disclosure) column.
type Column struct {
	ID       string
	Title    string
	Width    float64
	MinWidth float64
}

// OutlineOptions configures an Outline.
type OutlineOptions struct {
	Columns  []Column // empty: one headerless column
	OnSelect func(item uint64)
	// OnSelectNow, when set, gets the newly selected item at once, inside
	// AppKit's notification (OnSelect comes on a later turn): an owner that
	// selects items itself can tell that a selection it has not seen yet is
	// on its way. It must not change the outline.
	OnSelectNow func(item uint64)
	OnExpand    func(item uint64) // before an item expands (user or programmatic)
	OnExpanded  func(item uint64) // after an item expands (user or programmatic)
	OnCollapse  func(item uint64) // after an item collapses
	// OnColumnsMoved runs after the user drags a column to a new place
	// (not after SetColumnOrder).
	OnColumnsMoved func()
	OnDoubleClick  func(item uint64)
	// OnReclick runs after a plain single click on the row that was
	// already the only selected row before the click and stayed so
	// without toggling its disclosure state. It runs on the next turn
	// of the main loop.
	OnReclick func(item uint64)
	// Menu builds the context menu for the clicked item (0 = empty area).
	Menu func(item uint64) []MenuItem
	// OnLink runs after a click on a body cell's span with a Link, on the
	// next turn of the main loop, with the row's item and the link.
	OnLink      func(item uint64, link string)
	Alternating bool // alternating row backgrounds
	// SourceList marks an outline shown as a sidebar source list. AppKit
	// draws the text field of a source-list group row in its own section
	// font, whatever font the field has, so the group cells of such an
	// outline draw their title in a label of their own at the interface
	// size (groupHeadFontSize), and their rows, which AppKit keeps 19 pt
	// high, get the interface size's height (fitGroupRows).
	SourceList bool
	// AutomaticRowHeights sizes each row to its cell's Auto Layout height
	// (multi-line values). Row heights come from a Go delegate only
	// through forwarding (sizedSourceListClass): purego callbacks cannot
	// return floating-point values.
	AutomaticRowHeights bool
	// NoHorizontalScroll disables the horizontal scrollbar even with multiple columns.
	NoHorizontalScroll bool
	// OnKey sees key presses while the outline has focus, with the
	// selected item (0 = none); returning true consumes the key, false
	// leaves it to NSOutlineView (arrows, type-select).
	OnKey func(item uint64, key Key) bool
	// OnBlur runs after the outline stops being the first responder
	// (deferred to the next main-loop turn, outside AppKit's focus
	// change).
	OnBlur func()
	// Copy returns what Edit ▸ Copy (⌘C) puts on the pasteboard for the
	// selected item; "" disables Copy for it. Without Copy the outline
	// copies nothing.
	Copy func(item uint64) string
	// OnCommandClick sees a click with Command (and no other modifier)
	// on item; returning true consumes it, leaving the selection as it
	// was, false lets NSOutlineView handle it (Command toggles the
	// selection). It runs inside mouseDown:, so a handler that rebuilds
	// views defers that work.
	OnCommandClick func(item uint64) bool
	// DragText makes rows drag sources: an item drags its text as a
	// plain string, which the editor drops at the pointer; "" leaves the
	// item to DragItem (or undraggable).
	DragText func(item uint64) string
	// DragItem makes rows internal outline drag sources (using private UTI
	// OutlineDragType) when DragText returns "".
	DragItem func(item uint64) bool
	// SpringLoad reports whether hovering a drag over a collapsed expandable
	// target (with childIndex == -1) should spring-open it after 500 ms. When
	// nil, any collapsed expandable target may spring-open.
	SpringLoad func(dragged, target uint64) bool
	// ValidateDrop inspects a proposed internal outline drop (target == 0 is the
	// root; index == -1 is drop-on-item) and returns whether the drop is allowed
	// along with the retargeted (parent, childIndex).
	ValidateDrop func(dragged, target uint64, index int) (ok bool, parent uint64, childIndex int)
	// AcceptDrop performs a validated internal outline drop and reports whether
	// it succeeded. It runs inside an AppKit data-source callback, so any
	// outline Reload/Expand/Select must be deferred to the next main-loop turn.
	AcceptDrop func(dragged, target uint64, index int) bool
	// PersistentSelection draws the selection as a rounded accent-tinted
	// fill that looks the same whether or not the outline has focus, so
	// the sidebar trees keep showing the item in use (the open query, the
	// inspected table) after focus moves to the editor. Without it the
	// native selection fades to a faint grey when the outline loses focus.
	PersistentSelection bool
}

// selectionRowViewClass is the row view of outlines with
// PersistentSelection. drawSelectionInRect: paints the fill from the row's
// bounds (the dirty rect argument is ignored, as in drawRect:), and
// isEmphasized stays false so selected titles keep their label colour on
// the light tint instead of turning white.
var selectionRowViewClass = objc.LazyClass("BQUISelectionRowView", "NSTableRowView", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "_setDefaultKeyViewLoop", Fn: func(objc.ID, objc.SEL) {}},
		{Sel: "drawSelectionInRect:", Fn: func(self objc.ID, _ objc.SEL) {
			b := objc.Send[Rect](self, "bounds")
			r := MakeRect(b.Origin.X+selectionInsetX, b.Origin.Y+selectionInsetY,
				b.Size.Width-2*selectionInsetX, b.Size.Height-2*selectionInsetY)
			fill := objc.Msg(SystemColor("controlAccentColor"), "colorWithAlphaComponent:", selectionFill)
			FillRoundedRect(r, selectionRadius, fill)
		}},
		{Sel: "isEmphasized", Fn: func(objc.ID, objc.SEL) bool { return false }},
	}
})

const selectionRowViewID = "BQUISelectionRowView"

// outlineRowView is outlineView:rowViewForItem:: a reused persistent-selection
// row view for outlines that ask for it, else AppKit's default (nil).
func outlineRowView(self objc.ID, _ objc.SEL, ov, _ objc.ID) objc.ID {
	o, ok := outlines.Get(self)
	if !ok || !o.opts.PersistentSelection {
		return objc.Nil
	}

	rowID := objc.StaticString(selectionRowViewID)
	if rv := objc.MsgIDs(ov, "makeViewWithIdentifier:owner:", rowID, objc.Nil); rv != objc.Nil {
		return rv
	}

	rv := objc.Msg(objc.Msg(selectionRowViewClass(), "alloc"), "init")
	objc.Msg(rv, "setIdentifier:", rowID)

	return objc.Msg(rv, "autorelease")
}

// The persistent selection's look: the accent-tinted rounded fill the
// Workbooks tree used for the open query before 048fa76.
const (
	selectionFill   = 0.22
	selectionRadius = 5.0
	selectionInsetX = 4.0
	selectionInsetY = 1.0
)

// outlineCopyText is what copy: copies from outline view v ("" for none).
func outlineCopyText(v objc.ID) string {
	o, ok := outlineViews.Get(v)
	if !ok || o.opts.Copy == nil {
		return ""
	}

	sel := o.Selected()
	if sel == 0 {
		return ""
	}

	return o.opts.Copy(sel)
}

// validateOutlineMenuItem enables Edit ▸ Copy when the selection has
// text to copy. Other items get NSOutlineView's own validation, or
// AppKit's default rule (enabled when the view responds to the action).
func validateOutlineMenuItem(self objc.ID, cmd objc.SEL, item objc.ID) bool {
	action := objc.Send[objc.SEL](item, "action")
	if action == objc.Sel("copy:") {
		return outlineCopyText(self) != ""
	}

	if objc.Send[bool](objc.Cls("NSOutlineView"), "instancesRespondToSelector:", cmd) {
		return objc.SendSuperOf[bool](self, objc.Cls("NSOutlineView"), cmd, item)
	}

	if objc.RespondsTo(self, "validateUserInterfaceItem:") {
		return objc.Send[bool](self, "validateUserInterfaceItem:", item)
	}

	return objc.Send[bool](self, "respondsToSelector:", action)
}

// Key is a pressed key: its hardware key code and modifier flags.
type Key struct {
	Code  uint16
	Flags uint64
}

// Virtual key codes for outline keyboard shortcuts.
const (
	KeyReturn uint16 = 36  // kVK_Return
	KeyDelete uint16 = 51  // kVK_Delete (Backspace ⌫)
	KeyF2     uint16 = 120 // kVK_F2
)

// modifierMask keeps the user-pressed modifiers (Shift, Control, Option,
// Command) out of NSEvent.modifierFlags; function keys also report the
// Function flag, which is not a modifier here.
const modifierMask uint64 = 1<<17 | 1<<18 | 1<<19 | 1<<20

// Plain reports whether code was pressed without Shift/Control/Option/
// Command.
func (k Key) Plain(code uint16) bool { return k.Code == code && k.Flags&modifierMask == 0 }

// Command reports whether code was pressed with Command and no other
// Shift/Control/Option modifier.
func (k Key) Command(code uint16) bool { return k.Code == code && k.Flags&modifierMask == ModCommand }

// Outline is a Go-backed NSOutlineView inside an NSScrollView.
type Outline struct {
	Scroll objc.ID
	View   objc.ID

	src           OutlineSource
	opts          OutlineOptions
	resizePending bool
	moving        bool // SetColumnOrder is moving columns
	// manual holds the widths the user gave columns by hand (bounded by
	// the column count); sizing is set while SetColumnWidth resizes one.
	manual map[string]float64
	sizing bool
	// dataFamily draws the cells marked Data ("": as Mono says).
	dataFamily string
	// rowStyle0 and rowHeight0 are AppKit's row size style and height,
	// restored at the default interface size.
	rowStyle0  int64
	rowHeight0 float64
	// ctl is the outline's controller (data source and delegate); a
	// source list uses sizedCtl as its delegate instead while the
	// interface size is not the default (fitGroupRows).
	ctl, sizedCtl objc.ID
	// commandClicked is the item OnCommandClick last took, so the rest
	// of a ⌘-double-click on it is consumed too.
	commandClicked uint64
	// dragged records that mouseDown: initiated a pasteboard drag, so
	// OnReclick is suppressed when the drag tracking loop returns.
	dragged bool
	// batching is set inside BatchRowHeights; heightsPending records that
	// an InvalidateRowHeights was asked for meanwhile.
	batching, heightsPending bool
	// heightGen increments whenever row heights are invalidated or batched,
	// suppressing a stale deferred onColumnDidResize invalidation when Fit
	// already remeasured heights in the same turn.
	heightGen uint64
	// heightPasses counts the row-height passes run (tests, slow-show log).
	heightPasses int
	// bodies are the outline's live body cells (outline_body_darwin.go),
	// each removed when AppKit frees it; bodyDelegate is their text
	// views' shared delegate.
	bodies       map[objc.ID]*bodyCell
	bodyDelegate objc.ID
	// drawn is what each cell showed when its view was handed to AppKit,
	// by item and column (at most maxDrawnCells): RedrawVisible reloads
	// only the rows that changed (outline_redraw_darwin.go).
	drawn map[drawnKey]string

	// springTarget and springGen track the 500 ms spring-loaded hover timer
	// while dragging over a collapsed expandable row.
	springTarget uint64
	springGen    uint64
}

// OutlineDragType is the private pasteboard UTI for internal outline row drags.
const OutlineDragType = "com.bqui.outline-item"

const (
	outlineCellIconID  = "BQUIOutlineCellIcon"
	outlineCellPlainID = "BQUIOutlineCellPlain"
	outlineCellHeadID  = "BQUIOutlineCellHead"
	textCellID         = "BQUITextCell"
	// groupHeadFontSize is a source-list section title's size at the
	// default interface size, AppKit's own (measured in the VM, macOS 26).
	groupHeadFontSize = 11.0

	columnAutoresizeLastOnly    uint64 = 4
	columnResizeUserAndAuto     uint64 = 3
	defaultColumnWidth                 = 200.0
	monoFontSize                       = 11.0
	notificationObjectKeyString        = "NSObject"
	cellPad                            = 3.0
	dragOperationNone           uint64 = 0  // NSDragOperationNone
	dragOperationCopy           uint64 = 1  // NSDragOperationCopy
	dragOperationMove           uint64 = 16 // NSDragOperationMove
	springLoadDelay                    = 0.5
)

var (
	// outlineViews maps the NSOutlineView (a BQUIOutlineView) to its
	// Outline for keyDown:.
	outlineViews     objc.Registry[*Outline]
	outlineViewClass = objc.LazyClass("BQUIOutlineView", "NSOutlineView", nil, func() []objc.Method {
		return []objc.Method{{Sel: "keyDown:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
			if o, ok := outlineViews.Get(self); ok && o.opts.OnKey != nil {
				key := Key{Code: objc.Send[uint16](event, "keyCode"), Flags: objc.Send[uint64](event, "modifierFlags")}
				if o.opts.OnKey(o.Selected(), key) {
					return
				}
			}

			objc.SendSuperOf[objc.ID](self, objc.Cls("NSOutlineView"), cmd, event)
		}}, {Sel: "mouseDown:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
			o, ok := outlineViews.Get(self)
			if !ok {
				objc.SendSuperOf[objc.ID](self, objc.Cls("NSOutlineView"), cmd, event)

				return
			}

			if o.commandClick(event) {
				return
			}

			if o.opts.OnReclick == nil {
				objc.SendSuperOf[objc.ID](self, objc.Cls("NSOutlineView"), cmd, event)

				return
			}

			before := o.soleSelectedItem()
			wasExpanded := before != 0 && o.IsExpanded(before)
			prevEvent := objc.Msg(SharedApplication(), "currentEvent")
			o.dragged = false

			objc.SendSuperOf[objc.ID](self, objc.Cls("NSOutlineView"), cmd, event)

			if !o.dragged {
				endEvent := objc.Nil
				if cur := objc.Msg(SharedApplication(), "currentEvent"); cur != prevEvent && cur != event {
					endEvent = cur
				}

				if item := o.reclickedItem(before, wasExpanded, event, endEvent); item != 0 {
					o.later(func() { o.opts.OnReclick(item) })
				}
			}
		}}, {Sel: "resignFirstResponder", Fn: func(self objc.ID, cmd objc.SEL) bool {
			ok := objc.SendSuperOf[bool](self, objc.Cls("NSOutlineView"), cmd)
			if o, found := outlineViews.Get(self); ok && found && o.opts.OnBlur != nil {
				o.later(o.opts.OnBlur)
			}

			return ok
		}}, {Sel: "copy:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			if text := outlineCopyText(self); text != "" {
				CopyToPasteboard(text)
			}
		}}, {Sel: "draggingExited:", Fn: func(self objc.ID, cmd objc.SEL, info objc.ID) {
			if o, ok := outlineViews.Get(self); ok {
				o.cancelSpringHover()
			}

			objc.SendSuperOf[objc.ID](self, objc.Cls("NSOutlineView"), cmd, info)
		}}, {Sel: "validateMenuItem:", Fn: validateOutlineMenuItem}}
	})

	outlines     objc.Registry[*Outline]
	outlineClass = objc.LazyClass("BQUIOutlineController", "NSObject",
		[]string{"NSOutlineViewDataSource", "NSOutlineViewDelegate", "NSMenuDelegate"}, outlineMethods)

	// sizedSourceListBase is the delegate of a source-list outline at an
	// interface size other than the default (sizedSourceListClass adds
	// its row heights).
	sizedSourceListBase = objc.LazyClass("BQUISizedSourceListController", "BQUIOutlineController", nil,
		sizedSourceListMethods)
	sizedSourceListOnce sync.Once
)

// heightOfRowSel is the delegate method AppKit asks a row's height of,
// returning a CGFloat; groupRowHeight is the height AppKit gives a
// source-list group row without it (measured in the VM, macOS 26, at every
// row size style).
const (
	heightOfRowSel = "outlineView:heightOfRowByItem:"
	groupRowHeight = 19.0
)

// sizedSourceListClass is the outline controller that also answers
// outlineView:heightOfRowByItem:, through forwardInvocation: (a Go method
// cannot return a CGFloat). AppKit asks the heights of a delegate that has
// the method only, so a source-list outline switches to this controller
// while the interface size is not the default (fitGroupRows), and keeps
// AppKit's own heights, and no per-row cost, at the default size.
func sizedSourceListClass() objc.ID {
	cls := sizedSourceListBase()

	sizedSourceListOnce.Do(func() {
		if err := objc.AddForwardedMethod(objc.Class(cls), heightOfRowSel, "d@:@@"); err != nil {
			panic(err)
		}
	})

	return cls
}

func sizedSourceListMethods() []objc.Method {
	super := outlineClass() // registered before its subclass

	return []objc.Method{{Sel: "forwardInvocation:", Fn: func(self objc.ID, cmd objc.SEL, inv objc.ID) {
		if objc.Send[objc.SEL](inv, "selector") != objc.Sel(heightOfRowSel) {
			objc.SendSuperOf[objc.ID](self, super, cmd, inv)

			return
		}

		defer enterDelegate()()

		var item objc.ID

		objc.Msg(inv, "getArgument:atIndex:", unsafe.Pointer(&item), int64(3)) // after self, _cmd, the outline view

		height := 0.0
		if o, ok := outlines.Get(self); ok {
			height = o.sizedRowHeight(objc.Uint64(item))
		}

		objc.Msg(inv, "setReturnValue:", unsafe.Pointer(&height))
	}}}
}

// sizedRowHeight is an item's row height at an interface size other than
// the default: a group row's AppKit height scaled, else the outline's.
func (o *Outline) sizedRowHeight(item uint64) float64 {
	if o.src.Cell(item).Group {
		return math.Ceil(UISize(groupRowHeight))
	}

	return objc.Send[float64](o.View, "rowHeight")
}

// fitGroupRows gives a source-list outline the controller its interface
// size needs (sizedSourceListClass) and has AppKit measure its rows again.
func (o *Outline) fitGroupRows() {
	if !o.opts.SourceList {
		return
	}

	want := o.ctl
	if uiScaled() {
		if o.sizedCtl == objc.Nil {
			o.sizedCtl = objc.Msg(objc.Msg(sizedSourceListClass(), "alloc"), "init")
			outlines.Bind(o.sizedCtl, o)
			objc.Own(o.View, o.sizedCtl)
		}

		want = o.sizedCtl
	}

	if objc.Msg(o.View, "delegate") == want {
		return
	}

	// AppKit reads which methods a delegate has when it is set; setting
	// the same object again may keep what it read.
	objc.Msg(o.View, "setDelegate:", objc.Nil)
	objc.Msg(o.View, "setDelegate:", want)

	if n := o.Rows(); n > 0 {
		all := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", nsRange{Location: 0, Length: uint64(n)})
		objc.Msg(o.View, "noteHeightOfRowsWithIndexesChanged:", all)
	}
}

func outlineMethods() []objc.Method {
	get := outlines.Get

	return []objc.Method{
		{Sel: "outlineView:numberOfChildrenOfItem:", Fn: func(self objc.ID, _ objc.SEL, _, item objc.ID) int64 {
			defer enterDelegate()()

			o, ok := get(self)
			if !ok {
				return 0
			}

			return int64(len(o.src.Children(objc.Uint64(item))))
		}},
		{Sel: "outlineView:child:ofItem:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, index int64, item objc.ID) objc.ID {
			defer enterDelegate()()

			o, ok := get(self)
			if !ok {
				return objc.Nil
			}

			kids := o.src.Children(objc.Uint64(item))
			if index < 0 || int(index) >= len(kids) {
				return objc.Nil
			}

			return objc.Number(kids[index])
		}},
		{Sel: "outlineView:isItemExpandable:", Fn: func(self objc.ID, _ objc.SEL, _, item objc.ID) bool {
			defer enterDelegate()()

			o, ok := get(self)

			return ok && o.src.Expandable(objc.Uint64(item))
		}},
		{Sel: "outlineView:isGroupItem:", Fn: func(self objc.ID, _ objc.SEL, _, item objc.ID) bool {
			defer enterDelegate()()

			o, ok := get(self)

			return ok && o.src.Cell(objc.Uint64(item)).Group
		}},
		{Sel: "outlineView:viewForTableColumn:item:", Fn: func(self objc.ID, _ objc.SEL, ov, col, item objc.ID) objc.ID {
			defer enterDelegate()()

			o, ok := get(self)
			if !ok {
				return objc.Nil
			}

			return o.viewFor(ov, col, objc.Uint64(item))
		}},
		{Sel: "outlineView:rowViewForItem:", Fn: outlineRowView},
		{Sel: "outlineView:pasteboardWriterForItem:", Fn: outlinePasteboardWriter},
		{Sel: "outlineView:validateDrop:proposedItem:proposedChildIndex:", Fn: outlineValidateDrop},
		{Sel: "outlineView:acceptDrop:item:childIndex:", Fn: outlineAcceptDrop},
		{Sel: "outlineViewSelectionDidChange:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			defer enterDelegate()()

			if o, ok := get(self); ok {
				o.selectionChanged()
			}
		}},
		{Sel: "outlineViewItemWillExpand:", Fn: func(self objc.ID, _ objc.SEL, notif objc.ID) {
			defer enterDelegate()()

			if o, ok := get(self); ok {
				o.onItemWillExpand(notif)
			}
		}},
		{Sel: "outlineViewItemDidExpand:", Fn: outlineDidExpand},
		{Sel: "outlineViewItemDidCollapse:", Fn: outlineDidCollapse},
		{Sel: "outlineViewColumnDidMove:", Fn: outlineColumnDidMove},
		{Sel: "outlineViewColumnDidResize:", Fn: func(self objc.ID, _ objc.SEL, notif objc.ID) {
			defer enterDelegate()()

			if o, ok := get(self); ok {
				o.onColumnDidResize(notif)
			}
		}},
		{Sel: "menuNeedsUpdate:", Fn: func(self objc.ID, _ objc.SEL, menu objc.ID) {
			defer enterDelegate()()

			if o, ok := get(self); ok {
				o.rebuildMenu(menu)
			}
		}},
	}
}

// commandClick passes a ⌘-click on a row to OnCommandClick and reports
// whether it took the click. Only the first click of a run reaches the
// handler; the later clicks of a ⌘-double-click on the item it took are
// swallowed, so one gesture acts once.
func (o *Outline) commandClick(event objc.ID) bool {
	if o.opts.OnCommandClick == nil || objc.Send[uint64](event, "modifierFlags")&modifierMask != ModCommand {
		return false
	}

	at := objc.Send[Point](o.View, "convertPoint:fromView:", objc.Send[Point](event, "locationInWindow"), objc.Nil)

	row := objc.Send[int64](o.View, "rowAtPoint:", at)
	if row < 0 {
		return false
	}

	item := objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))
	if item == 0 {
		return false
	}

	if objc.Send[int64](event, "clickCount") > 1 {
		return item == o.commandClicked
	}

	o.commandClicked = 0
	if !o.opts.OnCommandClick(item) {
		return false
	}

	o.commandClicked = item

	return true
}

// soleSelectedItem returns the selected item when exactly one row is
// selected, else 0.
func (o *Outline) soleSelectedItem() uint64 {
	if objc.Send[int64](o.View, "numberOfSelectedRows") != 1 {
		return 0
	}

	row := objc.Send[int64](o.View, "selectedRow")
	if row < 0 {
		return 0
	}

	return objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))
}

// reclickedItem returns before when event was a plain single click on
// the row of before, before was the sole selected item before the click
// and remained so, its disclosure state did not toggle nor was its
// disclosure triangle clicked, and any mouse-up event dequeued during
// tracking (endEvent) landed on the same row; else 0.
func (o *Outline) reclickedItem(before uint64, wasExpanded bool, event, endEvent objc.ID) uint64 {
	const mods = ModShift | ModControl | ModOption | ModCommand

	if before == 0 || objc.Send[int64](event, "clickCount") != 1 || objc.Send[uint64](event, "modifierFlags")&mods != 0 {
		return 0
	}

	at := objc.Send[Point](o.View, "convertPoint:fromView:", objc.Send[Point](event, "locationInWindow"), objc.Nil)
	row := objc.Send[int64](o.View, "rowAtPoint:", at)

	if row < 0 || objc.Uint64(objc.Msg(o.View, "itemAtRow:", row)) != before || o.soleSelectedItem() != before {
		return 0
	}

	if o.IsExpanded(before) != wasExpanded {
		return 0
	}

	if cell := objc.Send[Rect](o.View, "frameOfOutlineCellAtRow:", row); pointInRect(at, cell) {
		return 0
	}

	if endEvent != objc.Nil &&
		objc.Send[uint64](endEvent, "type") == eventLeftMouseUp &&
		objc.Msg(endEvent, "window") == objc.Msg(o.View, "window") {
		upAt := objc.Send[Point](o.View, "convertPoint:fromView:", objc.Send[Point](endEvent, "locationInWindow"), objc.Nil)
		if objc.Send[int64](o.View, "rowAtPoint:", upAt) != row {
			return 0
		}
	}

	return before
}

func pointInRect(p Point, r Rect) bool {
	return r.Size.Width > 0 && r.Size.Height > 0 &&
		p.X >= r.Origin.X && p.X < r.Origin.X+r.Size.Width &&
		p.Y >= r.Origin.Y && p.Y < r.Origin.Y+r.Size.Height
}

// outlinePasteboardWriter is outlineView:pasteboardWriterForItem:: the item's
// DragText as an NSString, or an NSPasteboardItem with OutlineDragType when
// DragItem allows it, or nil (not draggable).
func outlinePasteboardWriter(self objc.ID, _ objc.SEL, _, item objc.ID) objc.ID {
	defer enterDelegate()()

	o, ok := outlines.Get(self)
	if !ok {
		return objc.Nil
	}

	id := objc.Uint64(item)
	if o.opts.DragText != nil {
		if text := o.opts.DragText(id); text != "" {
			o.dragged = true

			return nsString(text) // autoreleased; NSString is an NSPasteboardWriting
		}
	}

	if o.opts.DragItem != nil && o.opts.DragItem(id) {
		o.dragged = true

		return o.newDragPasteboardItem(id)
	}

	return objc.Nil
}

func (o *Outline) dragPayload(id uint64) string {
	return strconv.FormatUint(uint64(o.View), 16) + ":" + strconv.FormatUint(id, 10)
}

func (o *Outline) newDragPasteboardItem(id uint64) objc.ID {
	pbItem := objc.Msg(objc.New("NSPasteboardItem"), "autorelease")
	objc.Send[bool](pbItem, "setString:forType:", nsString(o.dragPayload(id)), objc.StaticString(OutlineDragType))

	return pbItem
}

func (o *Outline) draggedItemFromPasteboard(pboard objc.ID) (uint64, bool) {
	if pboard == objc.Nil {
		return 0, false
	}

	raw := objc.GoString(objc.Msg(pboard, "stringForType:", objc.StaticString(OutlineDragType)))
	if raw == "" {
		return 0, false
	}

	prefix := strconv.FormatUint(uint64(o.View), 16) + ":"
	rest, ok := strings.CutPrefix(raw, prefix)
	if !ok {
		return 0, false
	}

	id, err := strconv.ParseUint(rest, 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}

	return id, true
}

func (o *Outline) draggedItemFromInfo(info objc.ID) (uint64, bool) {
	if info == objc.Nil {
		return 0, false
	}

	return o.draggedItemFromPasteboard(objc.Msg(info, "draggingPasteboard"))
}

func (o *Outline) cancelSpringHover() {
	o.springTarget = 0
	o.springGen++
}

func (o *Outline) updateSpringHover(dragged, target uint64, index int64) {
	want := index == -1 && target != 0 && target != dragged &&
		o.src.Expandable(target) && !o.IsExpanded(target) &&
		(o.opts.SpringLoad == nil || o.opts.SpringLoad(dragged, target))
	if !want {
		o.cancelSpringHover()

		return
	}

	if o.springTarget == target {
		return
	}

	o.springTarget = target
	o.springGen++
	gen := o.springGen

	After(springLoadDelay, func() {
		got, alive := outlineViews.Get(o.View)
		if !alive || got != o || o.springGen != gen || o.springTarget != target {
			return
		}

		o.springTarget = 0
		if o.src.Expandable(target) && !o.IsExpanded(target) {
			o.Expand(target, false)
		}
	})
}

func outlineValidateDrop(self objc.ID, _ objc.SEL, ov, info, item objc.ID, index int64) uint64 {
	defer enterDelegate()()

	o, ok := outlines.Get(self)
	if !ok || o.opts.ValidateDrop == nil {
		return dragOperationNone
	}

	dragged, ok := o.draggedItemFromInfo(info)
	if !ok {
		o.cancelSpringHover()

		return dragOperationNone
	}

	target := objc.Uint64(item)
	o.updateSpringHover(dragged, target, index)

	allowed, newParent, newIndex := o.opts.ValidateDrop(dragged, target, int(index))
	if !allowed {
		return dragOperationNone
	}

	if newParent != target || int64(newIndex) != index {
		var dropItem objc.ID
		if newParent != 0 {
			dropItem = objc.Number(newParent)
		}

		objc.Msg(ov, "setDropItem:dropChildIndex:", dropItem, int64(newIndex))
	}

	return dragOperationMove
}

func outlineAcceptDrop(self objc.ID, _ objc.SEL, _, info, item objc.ID, index int64) bool {
	defer enterDelegate()()

	o, ok := outlines.Get(self)
	if !ok || o.opts.AcceptDrop == nil {
		return false
	}

	o.cancelSpringHover()

	dragged, ok := o.draggedItemFromInfo(info)
	if !ok {
		return false
	}

	return o.opts.AcceptDrop(dragged, objc.Uint64(item), int(index))
}

// later runs fn on the next turn of the main loop if o's view still
// exists then (Alive).
func (o *Outline) later(fn func()) {
	objc.Main(func() {
		if o.Alive() {
			fn()
		}
	})
}

// Alive reports whether o's view still exists: a window that closes frees
// its views, and their registry entries with them. Work deferred to a
// later turn of the main loop checks it before it messages the view.
func (o *Outline) Alive() bool {
	got, ok := outlineViews.Get(o.View)

	return ok && got == o
}

// NewOutline creates an outline view fed by src.
func NewOutline(src OutlineSource, opts OutlineOptions) *Outline {
	o := &Outline{src: src, opts: opts}
	o.View = objc.Msg(objc.Msg(outlineViewClass(), "alloc"), "init")
	outlineViews.Bind(o.View, o)

	o.initColumns(opts.Columns)

	objc.Msg(o.View, "setColumnAutoresizingStyle:", columnAutoresizeLastOnly)
	if len(opts.Columns) > 1 {
		objc.Msg(o.View, "setStyle:", tableStylePlain)
		objc.Msg(o.View, "setIntercellSpacing:", Size{Width: 3, Height: 2})
	}
	objc.Msg(o.View, "setFloatsGroupRows:", false)
	objc.Msg(o.View, "setUsesAlternatingRowBackgroundColors:", opts.Alternating && zebraRows)
	objc.Msg(o.View, "setAutoresizesOutlineColumn:", false)
	objc.Msg(o.View, "setUsesAutomaticRowHeights:", opts.AutomaticRowHeights)

	// The view keeps its controller (data source and delegate are weak).
	ctl := objc.Msg(objc.Msg(outlineClass(), "alloc"), "init")
	o.ctl = ctl
	outlines.Bind(ctl, o)
	objc.Msg(o.View, "setDataSource:", ctl)
	objc.Msg(o.View, "setDelegate:", objc.Own(o.View, ctl))

	if opts.OnDoubleClick != nil {
		fn := opts.OnDoubleClick
		objc.Msg(o.View, "setTarget:", objc.TargetFor(o.View, func(objc.ID) {
			row := objc.Send[int64](o.View, "clickedRow")
			if row >= 0 {
				fn(objc.Uint64(objc.Msg(o.View, "itemAtRow:", row)))
			}
		}))
		objc.Msg(o.View, "setDoubleAction:", objc.Sel(objc.ActionSelector))
	}

	configureOutlineDrag(o.View, opts)

	if opts.Menu != nil {
		menu := newMenu("")
		objc.Msg(menu, "setDelegate:", ctl)
		objc.Msg(o.View, "setMenu:", menu)
		objc.Release(menu)
	}

	// The scroll view keeps the outline view; the caller's view tree keeps
	// the scroll view (see the package doc on ownership).
	o.Scroll = objc.Msg(objc.New("NSScrollView"), "autorelease")
	objc.Msg(o.Scroll, "setDocumentView:", o.View)

	o.rowStyle0 = objc.Send[int64](o.View, "rowSizeStyle")
	o.rowHeight0 = objc.Send[float64](o.View, "rowHeight")

	if uiScaled() {
		o.applyRowHeight()
	}

	objc.Release(o.View)
	objc.Msg(o.Scroll, "setHasVerticalScroller:", true)
	objc.Msg(o.Scroll, "setHasHorizontalScroller:", len(opts.Columns) > 1 && !opts.NoHorizontalScroll)
	objc.Msg(o.Scroll, "setAutohidesScrollers:", true)
	objc.Msg(o.Scroll, "setDrawsBackground:", false)

	return o
}

func (o *Outline) initColumns(cols []Column) {
	if len(cols) == 0 {
		cols = []Column{{ID: "main"}}
		objc.Msg(o.View, "setHeaderView:", objc.Nil)
	}

	for i, c := range cols {
		col := objc.Msg(objc.Msg(objc.Cls("NSTableColumn"), "alloc"), "initWithIdentifier:", nsString(c.ID))
		objc.Msg(objc.Msg(col, "headerCell"), "setStringValue:", nsString(c.Title))
		fitHeaderCell(objc.Msg(col, "headerCell"), false, uiTitleSize())
		objc.Msg(col, "setResizingMask:", columnResizeUserAndAuto)

		if c.Width > 0 {
			objc.Msg(col, "setWidth:", c.Width)
		} else if len(cols) > 1 {
			objc.Msg(col, "setWidth:", defaultColumnWidth)
		}

		if c.MinWidth > 0 {
			objc.Msg(col, "setMinWidth:", c.MinWidth)
		}

		objc.Msg(o.View, "addTableColumn:", col)

		if i == 0 {
			objc.Msg(o.View, "setOutlineTableColumn:", col)
		}

		objc.Release(col)
	}
}

func configureOutlineDrag(view objc.ID, opts OutlineOptions) {
	var localMask, externalMask uint64
	if opts.DragText != nil {
		// Copy, never move: table rows stay in place. Drops in the editor are
		// local, drops in other apps are not.
		localMask |= dragOperationCopy
		externalMask |= dragOperationCopy
	}
	if opts.DragItem != nil {
		localMask |= dragOperationMove
	}
	if localMask != 0 || externalMask != 0 {
		objc.Msg(view, "setDraggingSourceOperationMask:forLocal:", localMask, true)
		objc.Msg(view, "setDraggingSourceOperationMask:forLocal:", externalMask, false)
	}
	if opts.ValidateDrop != nil || opts.AcceptDrop != nil {
		objc.Msg(view, "registerForDraggedTypes:", objc.Array(objc.StaticString(OutlineDragType)))
	}
}

// InvalidateRowHeights notifies the outline view that automatic row heights
// need recalculation and forces a layout pass.
func (o *Outline) InvalidateRowHeights() {
	if o == nil || o.View == objc.Nil {
		return
	}

	checkReentrancy("outline note heights")

	// A same-turn invalidation or batch supersedes any deferred resize pass.
	o.resizePending = false
	o.heightGen++

	if o.batching {
		o.heightsPending = true

		return
	}

	n := o.Rows()
	if n <= 0 {
		return
	}

	o.heightPasses++
	set := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", nsRange{Location: 0, Length: uint64(n)})
	objc.Msg(o.View, "noteHeightOfRowsWithIndexesChanged:", set)
	objc.Msg(o.View, "layoutSubtreeIfNeeded")
}

// BatchRowHeights runs fn, then measures the rows once if anything in fn
// asked for it (InvalidateRowHeights, and so RemeasureRowHeights, Expand
// and ExpandAll). Each pass measures every row in view, which for a tall
// wrapped row is the cost of showing it; a reload that expands, fits
// columns and shows a tab would otherwise measure the rows three times.
// Nested calls join the outer batch.
func (o *Outline) BatchRowHeights(fn func()) {
	if o == nil || o.View == objc.Nil || o.batching {
		fn()

		return
	}

	o.batching = true

	func() {
		defer func() { o.batching = false }()

		fn()
	}()

	if o.heightsPending {
		o.heightsPending = false
		o.InvalidateRowHeights()
	}
}

// HeightPasses returns how many row-height passes the outline has run.
func (o *Outline) HeightPasses() int { return o.heightPasses }

func (o *Outline) onColumnDidResize(notif objc.ID) {
	if notif != objc.Nil {
		col := objc.Msg(objc.Msg(notif, "userInfo"), "objectForKey:", objc.String("NSTableColumn"))

		userIndex := int64(-1)
		if header := objc.Msg(o.View, "headerView"); header != objc.Nil {
			userIndex = objc.Send[int64](header, "resizedColumn")
		}

		o.noteColumnResized(col, userIndex)
		o.resizeBodies(col)
	}

	if !o.opts.AutomaticRowHeights {
		return
	}

	if o.batching {
		o.heightsPending = true

		return
	}

	if o.resizePending {
		return
	}

	o.resizePending = true
	gen := o.heightGen
	o.later(func() {
		if !o.resizePending || o.heightGen != gen {
			return
		}

		o.resizePending = false
		o.InvalidateRowHeights()
	})
}

func (o *Outline) onItemWillExpand(notif objc.ID) {
	if o.opts.OnExpand == nil {
		return
	}

	o.opts.OnExpand(notificationItem(notif))
}

// outlineDidExpand is outlineViewItemDidExpand:.
func outlineDidExpand(self objc.ID, _ objc.SEL, notif objc.ID) {
	defer enterDelegate()()

	if o, ok := outlines.Get(self); ok && o.opts.OnExpanded != nil {
		o.opts.OnExpanded(notificationItem(notif))
	}
}

// outlineColumnDidMove is outlineViewColumnDidMove: (user drags, not
// SetColumnOrder).
func outlineColumnDidMove(self objc.ID, _ objc.SEL, _ objc.ID) {
	defer enterDelegate()()

	if o, ok := outlines.Get(self); ok && !o.moving && o.opts.OnColumnsMoved != nil {
		o.opts.OnColumnsMoved()
	}
}

// outlineDidCollapse is outlineViewItemDidCollapse:.
func outlineDidCollapse(self objc.ID, _ objc.SEL, notif objc.ID) {
	defer enterDelegate()()

	if o, ok := outlines.Get(self); ok && o.opts.OnCollapse != nil {
		o.opts.OnCollapse(notificationItem(notif))
	}
}

// notificationItem is the item an outline expand/collapse notification is
// about.
func notificationItem(notif objc.ID) uint64 {
	info := objc.Msg(notif, "userInfo")

	return objc.Uint64(objc.Msg(info, "objectForKey:", objc.String(notificationObjectKeyString)))
}

// Reload reloads item and its children (0 reloads everything). Expanded
// descendants stay expanded because item handles are identity-stable.
func (o *Outline) Reload(item uint64) {
	checkReentrancy("outline reload")

	if item == 0 {
		clear(o.drawn)
		objc.Msg(o.View, "reloadData")

		return
	}

	objc.Msg(o.View, "reloadItem:reloadChildren:", objc.Number(item), true)
}

// RedrawItem refreshes one item's row (not its children), e.g. after its
// cell content changed.
func (o *Outline) RedrawItem(item uint64) {
	checkReentrancy("outline redraw")
	objc.Msg(o.View, "reloadItem:", objc.Number(item))
}

// selectionChanged hands a selection change to the owner: OnSelectNow at
// once, OnSelect after AppKit finishes delivering the change.
func (o *Outline) selectionChanged() {
	if o.opts.OnSelectNow != nil {
		o.opts.OnSelectNow(o.Selected())
	}

	if o.opts.OnSelect != nil {
		o.later(func() { o.opts.OnSelect(o.Selected()) })
	}
}

// isHiddenOrDetached reports whether the outline is hidden or has no window.
func (o *Outline) isHiddenOrDetached() bool {
	return o == nil || o.View == objc.Nil ||
		objc.Send[bool](o.View, "isHiddenOrHasHiddenAncestor") ||
		objc.Msg(o.View, "window") == objc.Nil
}

// materializedRows returns the row indices currently backed by a live row
// view: rows inside visibleRect ∪ preparedContentRect plus any off-screen
// rows AppKit kept alive (body cells, firstResponder, or selected rows).
func (o *Outline) materializedRows() []int64 {
	r := unionRect(objc.Send[Rect](o.View, "visibleRect"), objc.Send[Rect](o.View, "preparedContentRect"))
	rows := objc.Send[nsRange](o.View, "rowsInRect:", r)

	n := o.Rows()
	first := min(int64(rows.Location), n)           //nolint:gosec // bounded by the row count
	end := min(int64(rows.Location+rows.Length), n) //nolint:gosec // bounded by the row count

	var out []int64

	for row := first; row < end; row++ {
		if objc.Msg(o.View, "rowViewAtRow:makeIfNecessary:", row, false) != objc.Nil {
			out = append(out, row)
		}
	}

	addPinned := func(row int64) {
		if row < 0 || row >= n || (row >= first && row < end) || slices.Contains(out, row) {
			return
		}

		if objc.Msg(o.View, "rowViewAtRow:makeIfNecessary:", row, false) != objc.Nil {
			out = append(out, row)
		}
	}

	for cell := range o.bodies {
		addPinned(objc.Send[int64](o.View, "rowForView:", cell))
	}

	if win := objc.Msg(o.View, "window"); win != objc.Nil {
		if fr := objc.Msg(win, "firstResponder"); fr != objc.Nil && fr != win {
			addPinned(objc.Send[int64](o.View, "rowForView:", fr))
		}
	}

	forEachIndex(objc.Msg(o.View, "selectedRowIndexes"), n, addPinned)

	return out
}

// forEachIndex calls fn for each index in an NSIndexSet below limit.
func forEachIndex(set objc.ID, limit int64, fn func(int64)) {
	if set == objc.Nil || limit <= 0 || objc.Send[uint64](set, "count") == 0 {
		return
	}

	maxIdx := uint64(limit)

	for idx := objc.Send[uint64](set, "firstIndex"); idx < maxIdx; {
		fn(int64(idx)) //nolint:gosec // idx < maxIdx == uint64(limit)

		next := objc.Send[uint64](set, "indexGreaterThanIndex:", idx)
		if next <= idx {
			break
		}

		idx = next
	}
}

// VisibleItems returns the item handles of rows currently backed by a live
// row view (visible, prepared, or pinned off-screen by AppKit).
func (o *Outline) VisibleItems() []uint64 {
	if o.isHiddenOrDetached() {
		return nil
	}

	var items []uint64

	for _, row := range o.materializedRows() {
		if item := objc.Uint64(objc.Msg(o.View, "itemAtRow:", row)); item != 0 {
			items = append(items, item)
		}
	}

	return items
}

func (o *Outline) hasCellView(item uint64, column string) bool {
	if o.isHiddenOrDetached() || item == 0 {
		return false
	}

	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String(column))

	if row < 0 || col < 0 {
		return false
	}

	return objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, false) != objc.Nil
}

// RestyleBodies updates live body cells in column in place using spans(item),
// falling back to reloading rows whose text changed and invalidating row
// heights only when a row reloaded. Hidden or detached outlines reload in full.
func (o *Outline) RestyleBodies(column string, spans func(item uint64) ([]Span, bool)) {
	if o == nil || o.View == objc.Nil {
		return
	}

	if o.isHiddenOrDetached() {
		o.Reload(0)

		return
	}

	reloaded := false

	for _, item := range o.VisibleItems() {
		sp, ok := spans(item)
		if !ok || !o.hasCellView(item, column) {
			continue
		}

		if o.RestyleBody(item, column, sp) {
			continue
		}

		o.RedrawItem(item)
		reloaded = true
	}

	if reloaded {
		o.InvalidateRowHeights()
	}
}

// RedrawItems reloads live rows matching match(item) and invalidates row
// heights so off-screen rows remeasure on demand. Hidden or detached outlines
// reload in full.
func (o *Outline) RedrawItems(match func(item uint64) bool) {
	if o == nil || o.View == objc.Nil {
		return
	}

	if o.isHiddenOrDetached() {
		o.Reload(0)

		return
	}

	for _, item := range o.VisibleItems() {
		if match(item) {
			o.RedrawItem(item)
		}
	}

	o.InvalidateRowHeights()
}

// RedrawVisible refreshes the rows on screen and those AppKit prepared
// around them (their content changed, not their number); the others are
// asked for as they scroll in. Its cost follows the view, not the rows.
//
// With automatic row heights the rows reload one item at a time
// (reloadItem:), and only those whose cells would change (redrawChanged).
// reloadDataForRowIndexes:columnIndexes: there leaves the table's layout
// holding the cell views it replaced: a freed one (a cell with buttons is
// made fresh each time) was messaged by the next resize (NSZombieEnabled
// names an NSTableCellView; without it the app crashed in
// -[NSTableRowData _updateConstraintsAtColumn:row:rowView:]), and a
// reused one, moved to another row, raised "no common ancestor". The
// same call on a hidden outline was an earlier form of this crash.
// Without automatic row heights it stays: one call, the cheapest.
//
// A hidden or window-less outline reloads in full: it has no visible
// rect to find its rows by, and it makes no views until it shows.
func (o *Outline) RedrawVisible() {
	if o == nil || o.View == objc.Nil {
		return
	}

	checkReentrancy("outline redraw")

	if o.isHiddenOrDetached() {
		objc.Msg(o.View, "reloadData")

		return
	}

	if objc.Send[bool](o.View, "usesAutomaticRowHeights") {
		o.redrawChanged(o.materializedRows())

		return
	}

	cols := objc.Send[uint64](objc.Msg(o.View, "tableColumns"), "count")
	liveRows := o.materializedRows()
	if len(liveRows) == 0 || cols == 0 {
		return
	}

	objc.WithPool(func() {
		rowSet := objc.Msg(objc.Cls("NSMutableIndexSet"), "indexSet")
		for _, row := range liveRows {
			objc.Msg(rowSet, "addIndex:", uint64(row)) //nolint:gosec // materializedRows filters row >= 0
		}
		colSet := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndexesInRange:", nsRange{Location: 0, Length: cols})
		objc.Msg(o.View, "reloadDataForRowIndexes:columnIndexes:", rowSet, colSet)
	})
}

// Expand expands item; recursive also expands its descendants. Item 0 is the
// root, so Expand(0, true) expands the whole tree.
func (o *Outline) Expand(item uint64, recursive bool) {
	if o == nil || o.View == objc.Nil {
		return
	}

	checkReentrancy("outline expand")

	target := objc.Nil
	if item != 0 {
		target = objc.Number(item)
	}

	if o.opts.AutomaticRowHeights {
		objc.Msg(o.View, "setUsesAutomaticRowHeights:", false)
	}

	objc.Msg(o.View, "expandItem:expandChildren:", target, recursive)

	if o.opts.AutomaticRowHeights {
		objc.Msg(o.View, "setUsesAutomaticRowHeights:", true)
		o.InvalidateRowHeights()
	}
}

// ExpandAll expands each item in order, toggling automatic row heights and
// invalidating row heights once after all expansions complete.
func (o *Outline) ExpandAll(items []uint64) {
	if o == nil || o.View == objc.Nil || len(items) == 0 {
		return
	}

	checkReentrancy("outline expand")

	if o.opts.AutomaticRowHeights {
		objc.Msg(o.View, "setUsesAutomaticRowHeights:", false)
	}

	for _, item := range items {
		target := objc.Nil
		if item != 0 {
			target = objc.Number(item)
		}

		objc.Msg(o.View, "expandItem:expandChildren:", target, false)
	}

	if o.opts.AutomaticRowHeights {
		objc.Msg(o.View, "setUsesAutomaticRowHeights:", true)
		o.InvalidateRowHeights()
	}
}

// Collapse collapses item; children also collapses its descendants. Item 0
// is the root, so Collapse(0, true) collapses the whole tree.
func (o *Outline) Collapse(item uint64, children bool) {
	if o == nil || o.View == objc.Nil {
		return
	}

	checkReentrancy("outline collapse")

	target := objc.Nil
	if item != 0 {
		target = objc.Number(item)
	}

	objc.Msg(o.View, "collapseItem:collapseChildren:", target, children)
}

// SetColumnWidth sets the width of the column with identifier id, if any.
func (o *Outline) SetColumnWidth(id string, w float64) {
	checkReentrancy("outline set column width")

	if col := objc.Msg(o.View, "tableColumnWithIdentifier:", objc.String(id)); col != objc.Nil {
		o.sizing = true
		defer func() { o.sizing = false }()

		objc.Msg(col, "setWidth:", w)
	}
}

// noteColumnResized records a column the user resized. userIndex is the
// header's resizedColumn: AppKit sets it only while the user drags a
// divider, so resizes made by code, and the compensating resizes of other
// columns, are not the user's.
func (o *Outline) noteColumnResized(col objc.ID, userIndex int64) {
	if o.sizing || userIndex < 0 || col == objc.Nil {
		return
	}

	cols := objc.Msg(o.View, "tableColumns")
	if uint64(userIndex) >= objc.Send[uint64](cols, "count") || objc.Msg(cols, "objectAtIndex:", uint64(userIndex)) != col {
		return
	}

	o.SetUserWidth(objc.GoString(objc.Msg(col, "identifier")), objc.Send[float64](col, "width"))
}

// UserWidth returns the width the user gave column id by hand, if any;
// fitting code should keep it (AppKit's own autoresizing may have
// changed the column since).
func (o *Outline) UserWidth(id string) (float64, bool) {
	w, ok := o.manual[id]

	return w, ok
}

// SetUserWidth records w as the width the user gave column id (w <= 0
// forgets it), for tests and for restoring a column the user sized.
func (o *Outline) SetUserWidth(id string, w float64) {
	if w <= 0 {
		delete(o.manual, id)

		return
	}

	if o.manual == nil {
		o.manual = make(map[string]float64)
	}

	o.manual[id] = w
}

// ResetUserSizes forgets the columns the user resized.
func (o *Outline) ResetUserSizes() { clear(o.manual) }

// SetOnHeaderDividerDoubleClick installs a header view that calls fn with the
// identifier of the user-resizable column to the left of a double-clicked
// header divider. Does nothing on headerless outlines.
func (o *Outline) SetOnHeaderDividerDoubleClick(fn func(column string)) {
	if o == nil || o.View == objc.Nil || fn == nil {
		return
	}

	installHeaderView(o.View, headerHooks{view: o.View, onDividerClick: fn})
}

// IsExpanded reports whether item is expanded.
func (o *Outline) IsExpanded(item uint64) bool {
	return objc.Send[bool](o.View, "isItemExpanded:", objc.Number(item))
}

// Rows returns the number of visible rows.
func (o *Outline) Rows() int64 {
	return objc.Send[int64](o.View, "numberOfRows")
}

// Select selects item's row (if visible) and scrolls to it.
func (o *Outline) Select(item uint64) bool {
	checkReentrancy("outline select")

	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	if row < 0 {
		return false
	}

	set := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndex:", uint64(row))
	objc.Msg(o.View, "selectRowIndexes:byExtendingSelection:", set, false)
	objc.Msg(o.View, "scrollRowToVisible:", row)

	return true
}

// Deselect clears the selection.
func (o *Outline) Deselect() {
	checkReentrancy("outline deselect")
	objc.Msg(o.View, "deselectAll:", objc.Nil)
}

// Selected returns the selected item handle, or 0.
func (o *Outline) Selected() uint64 {
	row := objc.Send[int64](o.View, "selectedRow")
	if row < 0 {
		return 0
	}

	return objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))
}

// rebuildMenu refills the context menu; removing the old items frees
// their targets.
func (o *Outline) rebuildMenu(menu objc.ID) {
	objc.Msg(menu, "removeAllItems")

	item := uint64(0)
	if row := objc.Send[int64](o.View, "clickedRow"); row >= 0 {
		item = objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))
	}

	for _, it := range o.opts.Menu(item) {
		addItem(menu, it)
	}
}

func (o *Outline) viewFor(ov, col objc.ID, item uint64) objc.ID {
	colID := ""
	if col != objc.Nil {
		colID = objc.GoString(objc.Msg(col, "identifier"))
	}

	outlineCol := objc.Msg(ov, "outlineTableColumn")
	if col == objc.Nil || col == outlineCol {
		c := o.src.Cell(item)
		o.noteDrawn(item, colID, outlineCellContent(c))

		return o.outlineCell(ov, c)
	}

	cs, ok := o.src.(ColumnSource)
	if !ok {
		return objc.Nil
	}

	c := cs.CellText(item, colID)
	if !c.Body {
		o.noteDrawn(item, colID, textCellContent(c))
	}

	if c.Body && o.opts.AutomaticRowHeights {
		return o.showBody(ov, col, c)
	}

	return textCell(ov, c, o.opts.AutomaticRowHeights, o.dataFamily)
}

// SetDataFamily draws the cells marked Data in a font family at the mono
// cell size ("": as their Mono flag says) and redraws the outline.
func (o *Outline) SetDataFamily(family string) {
	if family == o.dataFamily {
		return
	}

	o.dataFamily = family

	objc.Msg(o.View, "reloadData")
}

// dataFonts is the data family's cell fonts at the mono cell size.
func dataFonts(family string) *fontSet { return fontsAt(family, UISize(monoFontSize)) }

func outlineCellViewID(c OutlineCell, auto bool) string {
	hasIcon := c.Symbol != "" && !c.Group

	id := outlineCellPlainID
	if hasIcon {
		id = outlineCellIconID
	}

	if c.Wrap {
		id += "Wrap"
		if c.CharWrap {
			id += "Char"
		}
	}

	if auto {
		id += "Auto"
	}

	return id + uiCellTag() // cells built at another interface size keep its font
}

func (o *Outline) outlineCell(ov objc.ID, c OutlineCell) objc.ID {
	if c.Group && o.opts.SourceList {
		return groupHeadCell(ov, c)
	}

	auto := o.opts.AutomaticRowHeights
	hasIcon := c.Symbol != "" && !c.Group
	id := outlineCellViewID(c, auto)

	cell := objc.MsgIDs(ov, "makeViewWithIdentifier:owner:", objc.StaticString(id), objc.Nil)
	if cell == objc.Nil {
		cell = newOutlineCellWithBreak(id, hasIcon, c.Wrap, c.CharWrap, auto)
	}

	applyOutlineCell(cell, c)

	return cell
}

// groupHeadCell is a source-list section head: its title in a label that
// is not the cell's textField, which AppKit would draw in its own section
// font at any interface size. The label keeps AppKit's look (semibold,
// the secondary label color, its place in the row) at groupHeadFontSize
// scaled, in a row as much higher than AppKit's as the interface size
// is (fitGroupRows).
func groupHeadCell(ov objc.ID, c OutlineCell) objc.ID {
	id := outlineCellHeadID + uiCellTag()

	cell := objc.MsgIDs(ov, "makeViewWithIdentifier:owner:", objc.StaticString(id), objc.Nil)
	if cell == objc.Nil {
		cell = newGroupHeadCell(id)
	}

	SetString(groupHeadLabel(cell), c.Title)
	objc.Msg(cell, "setToolTip:", stringOrNil(c.ToolTip))

	return cell
}

func newGroupHeadCell(id string) objc.ID {
	cell := objc.New("NSTableCellView")
	SetIdentifier(cell, id)

	label := truncatingLabelCell()
	objc.Msg(label, "setFont:", UIFont(groupHeadFontSize, WeightSemibold, false))
	objc.Msg(label, "setTextColor:", SystemColor("secondaryLabelColor"))
	UseAutoLayout(label)
	objc.Msg(cell, "addSubview:", label)

	Activate(
		Equal(Anchor(label, "leadingAnchor"), Anchor(cell, "leadingAnchor"), 2),
		Equal(Anchor(label, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -2),
		Equal(Anchor(label, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 1),
	)

	return objc.Msg(cell, "autorelease")
}

// groupHeadLabel is a section head cell's title label.
func groupHeadLabel(cell objc.ID) objc.ID {
	return objc.Msg(objc.Msg(cell, "subviews"), "firstObject")
}

// GroupHeadFont is the font a source-list section head draws its title
// in, or nil when cell is not one (tests).
func GroupHeadFont(cell objc.ID) objc.ID {
	if cell == objc.Nil || !strings.HasPrefix(objc.GoString(objc.Msg(cell, "identifier")), outlineCellHeadID) {
		return objc.Nil
	}

	return objc.Msg(groupHeadLabel(cell), "font")
}

func applyOutlineCell(cell objc.ID, c OutlineCell) {
	tf := objc.Msg(cell, "textField")
	SetString(tf, c.Title)
	setSecondary(tf, c.Secondary)
	setItalic(tf, c.Italic) // cells are reused: upright again when not

	if c.Symbol != "" && !c.Group {
		if img := objc.Msg(cell, "imageView"); img != objc.Nil {
			objc.Msg(img, "setImage:", SymbolImage(c.Symbol, ""))
			objc.Msg(img, "setHidden:", false)
		}
	}

	objc.Msg(cell, "setToolTip:", stringOrNil(c.ToolTip))
}

// newOutlineCell builds an outline cell, omitting the leading icon view and its
// gutter when hasIcon is false.
func newOutlineCell(id string, hasIcon, wrap, auto bool) objc.ID {
	return newOutlineCellWithBreak(id, hasIcon, wrap, false, auto)
}

func newOutlineCellWithBreak(id string, hasIcon, wrap, charWrap, auto bool) objc.ID {
	const iconSize, gap = 16.0, 6.0

	cell := objc.New("NSTableCellView")
	SetIdentifier(cell, id)

	var tf objc.ID
	if wrap {
		mode := lineBreakByWordWrapping
		if charWrap {
			mode = lineBreakByCharWrapping
		}

		tf = newWrappingCellField(false, mode)
	} else {
		tf = truncatingLabelCell()
	}

	UseAutoLayout(tf)
	SetHuggingPriority(tf, OrientVertical, PriorityDefaultLow)
	objc.Msg(cell, "addSubview:", tf)
	objc.Msg(cell, "setTextField:", tf)

	constraints := []objc.ID{
		Equal(Anchor(tf, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -2),
	}

	if hasIcon {
		img := objc.New("NSImageView")
		UseAutoLayout(img)
		objc.Msg(cell, "addSubview:", img)
		objc.Msg(cell, "setImageView:", img)
		objc.Release(img)

		constraints = append(constraints,
			Equal(Anchor(img, "leadingAnchor"), Anchor(cell, "leadingAnchor"), 2),
			EqualConst(Anchor(img, "widthAnchor"), iconSize),
			EqualConst(Anchor(img, "heightAnchor"), iconSize),
			Equal(Anchor(tf, "leadingAnchor"), Anchor(img, "trailingAnchor"), gap),
		)

		if auto {
			constraints = append(constraints, Equal(Anchor(img, "topAnchor"), Anchor(cell, "topAnchor"), cellPad))
		} else {
			constraints = append(constraints, Equal(Anchor(img, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0))
		}
	} else {
		constraints = append(constraints, Equal(Anchor(tf, "leadingAnchor"), Anchor(cell, "leadingAnchor"), 2))
	}

	if auto {
		constraints = append(constraints,
			Equal(Anchor(tf, "topAnchor"), Anchor(cell, "topAnchor"), cellPad),
			Equal(Anchor(tf, "bottomAnchor"), Anchor(cell, "bottomAnchor"), -cellPad),
		)
	} else {
		constraints = append(constraints, Equal(Anchor(tf, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0))
	}

	Activate(constraints...)

	return objc.Msg(cell, "autorelease")
}

func textCellViewID(c CellText, auto bool) string {
	id := textCellID
	if c.Wrap {
		id += "Wrap"
		if c.CharWrap {
			id += "Char"
		}
	}

	if auto {
		id += "Auto"
	}

	return id
}

func textCell(ov objc.ID, c CellText, auto bool, dataFamily string) objc.ID {
	id := textCellViewID(c, auto)

	var cell objc.ID
	if len(c.Buttons) > 0 {
		cell = newTextCellView("", c.Wrap, c.CharWrap, auto, c.Buttons)
	} else {
		cell = objc.MsgIDs(ov, "makeViewWithIdentifier:owner:", objc.StaticString(id), objc.Nil)
		if cell == objc.Nil {
			cell = newTextCellWithBreak(id, c.Wrap, c.CharWrap, auto)
		}
	}

	applyTextCell(cell, c, cellFont(c, dataFamily))

	return cell
}

func applyTextCell(cell objc.ID, c CellText, font objc.ID) {
	tf := objc.Msg(cell, "textField")
	if len(c.Spans) == 0 {
		SetString(tf, c.Text)
	}

	setSecondary(tf, c.Secondary)

	if c.Color != objc.Nil {
		objc.Msg(tf, "setTextColor:", c.Color)
	}

	objc.MsgIDs(tf, "setFont:", font)

	align := TextAlignmentLeft
	if c.Right {
		align = TextAlignmentRight
	}

	objc.Msg(tf, "setAlignment:", align)
	objc.Msg(cell, "setToolTip:", stringOrNil(c.ToolTip))

	// Colored runs replace the plain text; a reused cell gets plain text
	// again from SetString above.
	if len(c.Spans) > 0 {
		text := attributed(c.Spans, font)
		addSpanBackgrounds(text, c.Spans)
		setAttributedCellText(tf, text, align)
	}
}

// cellFont is the font an outline text cell draws c in: the data family
// for Data cells when the outline has one, the monospaced system font for
// Mono cells, else the interface font.
func cellFont(c CellText, dataFamily string) objc.ID {
	switch {
	case c.Data && dataFamily != "":
		fs := dataFonts(dataFamily)
		if c.Italic {
			return fs.italic
		}

		return fs.regular
	case c.Mono:
		return objc.Msg(objc.Cls("NSFont"), "monospacedSystemFontOfSize:weight:", UISize(monoFontSize), 0.0)
	}

	return uiSystemFont()
}

// setAttributedCellText shows text (an NSMutableAttributedString) in tf
// with tf's own line breaking and alignment: an attributed value's default
// paragraph style would replace them.
func setAttributedCellText(tf, text objc.ID, align int64) {
	style := objc.Msg(objc.Msg(objc.Cls("NSMutableParagraphStyle"), "alloc"), "init")
	objc.Msg(style, "setLineBreakMode:", objc.Send[uint64](tf, "lineBreakMode"))
	objc.Msg(style, "setAlignment:", align)

	length := objc.Send[uint64](text, "length")
	objc.Msg(text, "addAttribute:value:range:", objc.String("NSParagraphStyle"), style, objc.Range{Location: 0, Length: length})
	objc.Release(style)
	objc.Msg(tf, "setAttributedStringValue:", text)
}

func newTextCell(id string, wrap, auto bool) objc.ID {
	return newTextCellWithBreak(id, wrap, false, auto)
}

func newTextCellWithBreak(id string, wrap, charWrap, auto bool) objc.ID {
	return newTextCellView(id, wrap, charWrap, auto, nil)
}

// cellButtonGap separates a cell's text from its buttons.
const cellButtonGap = 4.0

// newTextCellView builds a text cell, with buttons at its trailing edge
// when given. A cell with buttons has no identifier: its buttons run one
// row's actions, so NSOutlineView must never reuse it for another row.
func newTextCellView(id string, wrap, charWrap, auto bool, buttons []CellButton) objc.ID {
	cell := objc.New("NSTableCellView")
	if id != "" {
		SetIdentifier(cell, id)
	}

	var tf objc.ID
	if wrap {
		mode := lineBreakByWordWrapping
		if charWrap {
			mode = lineBreakByCharWrapping
		}

		tf = newWrappingCellField(true, mode)
	} else {
		tf = truncatingLabelCell()
		objc.Msg(tf, "setSelectable:", true)
	}

	UseAutoLayout(tf)
	SetHuggingPriority(tf, OrientVertical, PriorityDefaultLow)
	objc.Msg(cell, "addSubview:", tf)
	objc.Msg(cell, "setTextField:", tf)

	constraints := []objc.ID{Equal(Anchor(tf, "leadingAnchor"), Anchor(cell, "leadingAnchor"), 2)}

	if len(buttons) == 0 {
		constraints = append(constraints, Equal(Anchor(tf, "trailingAnchor"), Anchor(cell, "trailingAnchor"), -2))

		if auto {
			constraints = append(constraints,
				Equal(Anchor(tf, "topAnchor"), Anchor(cell, "topAnchor"), cellPad),
				Equal(Anchor(tf, "bottomAnchor"), Anchor(cell, "bottomAnchor"), -cellPad),
			)
		} else {
			constraints = append(constraints, Equal(Anchor(tf, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0))
		}

		Activate(constraints...)

		return objc.Msg(cell, "autorelease")
	}

	// The buttons line up at the cell's trailing edge, the text taking the
	// rest, so every row's buttons share one column. They are taller than
	// a line: in rows sized to their cells they sit at the top, beside the
	// first line, and the row grows to hold them; otherwise all is
	// centered.
	if auto {
		constraints = append(constraints,
			Equal(Anchor(tf, "topAnchor"), Anchor(cell, "topAnchor"), cellPad),
			LessOrEqual(Anchor(tf, "bottomAnchor"), Anchor(cell, "bottomAnchor"), -cellPad),
		)
	} else {
		constraints = append(constraints, Equal(Anchor(tf, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0))
	}

	trailing := Anchor(cell, "trailingAnchor")
	inset := -2.0

	for _, b := range slices.Backward(buttons) {
		v := IconButton(b.Icon, b.Tip, b.Run)
		objc.Msg(cell, "addSubview:", v)

		constraints = append(constraints, Equal(Anchor(v, "trailingAnchor"), trailing, inset))
		if auto {
			constraints = append(constraints,
				Equal(Anchor(v, "topAnchor"), Anchor(cell, "topAnchor"), 0),
				LessOrEqual(Anchor(v, "bottomAnchor"), Anchor(cell, "bottomAnchor"), 0),
			)
		} else {
			constraints = append(constraints, Equal(Anchor(v, "centerYAnchor"), Anchor(cell, "centerYAnchor"), 0))
		}

		trailing, inset = Anchor(v, "leadingAnchor"), 0
	}

	constraints = append(constraints, Equal(trailing, Anchor(tf, "trailingAnchor"), cellButtonGap))

	Activate(constraints...)

	return objc.Msg(cell, "autorelease")
}

// truncatingLabelCell is a one-line label for a text cell. A label's default
// horizontal compression resistance (750) outranks the cell's free width, so
// the cell grows to the text's full width and draws over the next column.
// Lowering it lets the label shrink, and it truncates with "…" inside the
// column's width.
func truncatingLabelCell() objc.ID {
	tf := Label("", 0)
	SetCompressionResistance(tf, OrientHorizontal, PriorityDefaultLow)

	return tf
}

func newWrappingCellField(selectable bool, lineBreak uint64) objc.ID {
	tf := objc.Msg(objc.Cls("NSTextField"), "wrappingLabelWithString:", objc.String(""))
	objc.Msg(tf, "setSelectable:", selectable)
	objc.Msg(tf, "setLineBreakMode:", lineBreak)
	objc.Msg(tf, "setMaximumNumberOfLines:", int64(0))
	objc.Msg(tf, "setUsesSingleLineMode:", false)
	SetCompressionResistance(tf, OrientHorizontal, PriorityDefaultLow)
	SetCompressionResistance(tf, OrientVertical, PriorityDefaultHigh)

	return tf
}

func setSecondary(tf objc.ID, secondary bool) {
	color := "labelColor"
	if secondary {
		color = "secondaryLabelColor"
	}

	objc.Msg(tf, "setTextColor:", objc.Msg(objc.Cls("NSColor"), color))
}

// setItalic sets a text field's font in italics or upright, keeping its
// family and size (as setHeaderFont does for column titles).
func setItalic(tf objc.ID, italic bool) {
	font := objc.Msg(tf, "font")
	if font == objc.Nil || FontIsItalic(font) == italic {
		return
	}

	sel := "convertFont:toNotHaveTrait:"
	if italic {
		sel = "convertFont:toHaveTrait:"
	}

	fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")
	objc.Msg(tf, "setFont:", objc.Msg(fm, sel, font, italicFontMask))
}

// TitleItalic reports whether item's shown title is drawn in italics; ok
// is false when its row is not shown (smoke checks).
func (o *Outline) TitleItalic(item uint64) (italic, ok bool) {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	if row < 0 {
		return false, false
	}

	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", int64(0), row, true)
	if cell == objc.Nil {
		return false, false
	}

	tf := objc.Msg(cell, "textField")
	if tf == objc.Nil {
		return false, false
	}

	return FontIsItalic(objc.Msg(tf, "font")), true
}

// ShownSymbol is the SF Symbol item's outline cell shows: the name its
// image view holds, "" for a cell without one. ok is false when the item
// has no row. It reads the cell view, not the source, so a row a missed
// redraw left stale reads stale (tests and smoke checks).
func (o *Outline) ShownSymbol(item uint64) (symbol string, ok bool) {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	if row < 0 {
		return "", false
	}

	col := objc.Send[int64](objc.Msg(o.View, "tableColumns"), "indexOfObject:", objc.Msg(o.View, "outlineTableColumn"))
	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)
	if cell == objc.Nil {
		return "", false
	}

	img := objc.Msg(cell, "imageView")
	if img == objc.Nil || objc.Send[bool](img, "isHidden") {
		return "", true
	}

	return symbolName(objc.Msg(img, "image")), true
}

// symbolName is the name SymbolImage cached img under ("" for another
// image).
func symbolName(img objc.ID) string {
	for name, cached := range symbolImageCache {
		if cached == img {
			return name
		}
	}

	return ""
}

// FontIsItalic reports whether font has the italic trait (smoke checks).
func FontIsItalic(font objc.ID) bool {
	fm := objc.Msg(objc.Cls("NSFontManager"), "sharedFontManager")

	return objc.Send[uint64](fm, "traitsOfFont:", font)&italicFontMask != 0
}

func stringOrNil(s string) objc.ID {
	if s == "" {
		return objc.Nil
	}

	return nsString(s)
}

// Focused reports whether the outline is its window's first responder.
func (o *Outline) Focused() bool {
	w := objc.Msg(o.View, "window")

	return w != objc.Nil && objc.Msg(w, "firstResponder") == o.View
}

// Focus makes the outline the window's first responder.
func (o *Outline) Focus() {
	objc.Msg(objc.Msg(o.View, "window"), "makeFirstResponder:", o.View)
}

// SendKey delivers a synthetic key-down event to window's first responder
// (smoke checks): code is the key code, chars its characters.
func SendKey(window objc.ID, code uint16, chars string) {
	objc.Msg(window, "sendEvent:", NewKeyEvent(EventKeyDown, 0, objc.Send[int64](window, "windowNumber"), chars, code))
}

func (o *Outline) isGroupItem(item uint64) bool {
	return item != 0 && o.src != nil && o.src.Cell(item).Group
}

func (o *Outline) isGroupRow(row int64) bool {
	item := objc.Uint64(objc.Msg(o.View, "itemAtRow:", row))

	return item == 0 || o.isGroupItem(item)
}

func (o *Outline) selectRowIndex(row int64) bool {
	if row < 0 || row >= o.Rows() {
		return false
	}

	set := objc.Msg(objc.Cls("NSIndexSet"), "indexSetWithIndex:", uint64(row))
	objc.Msg(o.View, "selectRowIndexes:byExtendingSelection:", set, false)
	objc.Msg(o.View, "scrollRowToVisible:", row)

	return true
}

func (o *Outline) stepSelectableRow(start, n, dir int64, steps int) int64 {
	last := int64(-1)
	if start >= 0 && start < n && !o.isGroupRow(start) {
		last = start
	}

	remaining := steps
	for r := start + dir; r >= 0 && r < n && remaining > 0; r += dir {
		if o.isGroupRow(r) {
			continue
		}

		last = r
		remaining--
	}

	return last
}

// StepRow moves the outline selection by delta selectable rows (skipping group
// headers) and scrolls the destination row into view.
func (o *Outline) StepRow(delta int) bool {
	if o == nil || o.View == objc.Nil || delta == 0 {
		return false
	}

	checkReentrancy("outline step")

	n := o.Rows()
	if n <= 0 {
		return false
	}

	dir, steps := int64(1), delta
	if delta < 0 {
		dir, steps = -1, -delta
	}

	start := objc.Send[int64](o.View, "selectedRow")
	if start < 0 {
		if dir > 0 {
			start = -1
		} else {
			start = n
		}
	}

	target := o.stepSelectableRow(start, n, dir, steps)
	if target < 0 {
		return false
	}

	return o.selectRowIndex(target)
}

// JumpRow selects 0-based row (clamped to 0..Rows()-1), snapping to the
// nearest selectable (non-group) row when the clamped row is a group header,
// and scrolls it into view.
func (o *Outline) JumpRow(row int) bool {
	if o == nil || o.View == objc.Nil {
		return false
	}

	checkReentrancy("outline jump")

	n := o.Rows()
	if n <= 0 {
		return false
	}

	target := min(max(int64(row), 0), n-1)
	if !o.isGroupRow(target) {
		return o.selectRowIndex(target)
	}

	for r := target + 1; r < n; r++ {
		if !o.isGroupRow(r) {
			return o.selectRowIndex(r)
		}
	}

	for r := target - 1; r >= 0; r-- {
		if !o.isGroupRow(r) {
			return o.selectRowIndex(r)
		}
	}

	return false
}

// JumpEdge selects the first (when !end) or last (when end) selectable row and
// scrolls it into view.
func (o *Outline) JumpEdge(end bool) bool {
	if o == nil || o.View == objc.Nil {
		return false
	}

	n := o.Rows()
	if n <= 0 {
		return false
	}

	if end {
		return o.JumpRow(int(n - 1))
	}

	return o.JumpRow(0)
}

// PageMove moves the outline selection by halfPages half-viewports (Ctrl+D /
// Ctrl+U), skipping group rows and keeping the destination visible.
func (o *Outline) PageMove(halfPages int) bool {
	if o == nil || o.View == objc.Nil || halfPages == 0 {
		return false
	}

	n := o.Rows()
	if n <= 0 {
		return false
	}

	step := max(visibleTableRows(o.View)/2, 1)
	delta := clampDelta(halfPages, step, int(n))

	return o.StepRow(delta)
}

// ExpandSelected expands the selected item when it is expandable and
// collapsed. When it is already expanded and has a visible selectable child,
// it selects that first child.
func (o *Outline) ExpandSelected() bool {
	if o == nil || o.View == objc.Nil {
		return false
	}

	checkReentrancy("outline expand")

	item := o.Selected()
	if item == 0 {
		return false
	}

	obj := objc.Number(item)
	if !objc.Send[bool](o.View, "isExpandable:", obj) {
		return false
	}

	if !o.IsExpanded(item) {
		o.Expand(item, false)

		return true
	}

	row := objc.Send[int64](o.View, "rowForItem:", obj)
	if row >= 0 && row+1 < o.Rows() {
		nextObj := objc.Msg(o.View, "itemAtRow:", row+1)
		if nextObj != objc.Nil && objc.Uint64(objc.Msg(o.View, "parentForItem:", nextObj)) == item {
			if !o.isGroupItem(objc.Uint64(nextObj)) {
				return o.selectRowIndex(row + 1)
			}
		}
	}

	return false
}

// CollapseOrParent collapses the selected item if it is expanded; otherwise it
// selects the selected item's non-group parent item, if any.
func (o *Outline) CollapseOrParent() bool {
	if o == nil || o.View == objc.Nil {
		return false
	}

	checkReentrancy("outline collapse")

	item := o.Selected()
	if item == 0 {
		return false
	}

	if o.IsExpanded(item) {
		o.Collapse(item, false)

		return true
	}

	parent := objc.Uint64(objc.Msg(o.View, "parentForItem:", objc.Number(item)))
	if parent == 0 || o.isGroupItem(parent) {
		return false
	}

	return o.Select(parent)
}

func (o *Outline) hasGroupRows(n int64) bool {
	for r := range n {
		if o.isGroupRow(r) {
			return true
		}
	}

	return false
}

func (o *Outline) isSectionStartRow(r int64, hasGroups bool) bool {
	if o.isGroupRow(r) {
		return false
	}

	if hasGroups {
		return r == 0 || o.isGroupRow(r-1)
	}

	return objc.Send[int64](o.View, "levelForRow:", r) == 0
}

// StepSection moves the outline selection by delta sections ({ / }): between
// group-headed sections when the outline contains group rows, or between
// top-level rows otherwise.
func (o *Outline) StepSection(delta int) bool {
	if o == nil || o.View == objc.Nil || delta == 0 {
		return false
	}

	checkReentrancy("outline section")

	n := o.Rows()
	if n <= 0 {
		return false
	}

	hasGroups := o.hasGroupRows(n)

	dir, steps := int64(1), delta
	if delta < 0 {
		dir, steps = -1, -delta
	}

	cur := objc.Send[int64](o.View, "selectedRow")
	if cur < 0 && dir < 0 {
		cur = n
	}

	target := int64(-1)
	for r := cur + dir; r >= 0 && r < n && steps > 0; r += dir {
		if o.isSectionStartRow(r, hasGroups) {
			target = r
			steps--
		}
	}

	if target < 0 || !o.selectRowIndex(target) {
		return false
	}

	if hasGroups && target > 0 && o.isGroupRow(target-1) {
		objc.Msg(o.View, "scrollRowToVisible:", target-1)
		objc.Msg(o.View, "scrollRowToVisible:", target)
	}

	return true
}

// PopUpContextMenu opens opts.Menu for the currently selected item anchored at
// its row in the outline view.
func (o *Outline) PopUpContextMenu() bool {
	if o == nil || o.View == objc.Nil || o.opts.Menu == nil {
		return false
	}

	items := o.opts.Menu(o.Selected())
	if len(items) == 0 {
		return false
	}

	pt := Point{X: 16, Y: 16}
	if row := objc.Send[int64](o.View, "selectedRow"); row >= 0 && row < o.Rows() {
		objc.Msg(o.View, "scrollRowToVisible:", row)
		r := objc.Send[Rect](o.View, "rectOfRow:", row)
		indent := float64(max(objc.Send[int64](o.View, "levelForRow:", row), 0))*14 + 16
		pt = Point{X: r.Origin.X + indent, Y: r.Origin.Y + r.Size.Height}
	}

	PopUpMenuAt(o.View, pt, items)

	return true
}

// VisibleItemRects returns flipped window content-view target rectangles for
// visible selectable outline items (skipping group rows), bounded to limit.
func (o *Outline) VisibleItemRects(window objc.ID, limit int) []TargetRect {
	if o == nil || o.View == objc.Nil || window == objc.Nil || limit <= 0 || !IsVisible(o.View) {
		return nil
	}

	vis := objc.Send[Rect](o.View, "visibleRect")
	if vis.Size.Width <= 0 || vis.Size.Height <= 0 {
		return nil
	}

	rows := objc.Send[nsRange](o.View, "rowsInRect:", vis)
	if rows.Length == 0 {
		return nil
	}

	total := o.Rows()
	start := min(int64(rows.Location), total)           //nolint:gosec // bounded by row count
	end := min(int64(rows.Location+rows.Length), total) //nolint:gosec // bounded by row count

	out := make([]TargetRect, 0, min(int(end-start), limit))

	for r := start; r < end && len(out) < limit; r++ {
		item := objc.Uint64(objc.Msg(o.View, "itemAtRow:", r))
		if item == 0 || o.isGroupItem(item) {
			continue
		}

		rr := objc.Send[Rect](o.View, "rectOfRow:", r)
		cr, ok := ViewSubrectInContent(window, o.View, rr)
		if !ok {
			continue
		}

		out = append(out, TargetRect{
			Rect: cr,
			Row:  int(r),
			Item: item,
		})
	}

	return out
}
