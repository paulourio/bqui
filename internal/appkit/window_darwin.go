//go:build darwin

package appkit

import (
	"unsafe"

	pobjc "github.com/ebitengine/purego/objc"

	"github.com/paulourio/bqui/internal/objc"
)

// NSWindowStyleMask values.
const (
	WindowStyleTitled              uint64 = 1 << 0
	WindowStyleClosable            uint64 = 1 << 1
	WindowStyleMiniaturizable      uint64 = 1 << 2
	WindowStyleResizable           uint64 = 1 << 3
	WindowStyleFullSizeContentView uint64 = 1 << 15
)

const (
	backingStoreBuffered      uint64 = 2
	windowToolbarStyleUnified int64  = 3
	toolbarDisplayIconOnly    uint64 = 2
)

// NewWindow creates a titled, resizable window with a full-size content view,
// the standard layout for sidebar apps on macOS 26. The window is retained
// (+1) and not released when closed: the caller releases it after close.
func NewWindow(title string, frame Rect) objc.ID {
	style := WindowStyleTitled | WindowStyleClosable | WindowStyleMiniaturizable |
		WindowStyleResizable | WindowStyleFullSizeContentView

	w := objc.Msg(objc.Msg(windowClass(), "alloc"),
		"initWithContentRect:styleMask:backing:defer:", frame, style, backingStoreBuffered, false)
	objc.Msg(w, "setTitle:", nsString(title))
	objc.Msg(w, "setReleasedWhenClosed:", false)
	// bqui saves and restores its windows itself (store.Layout); AppKit's
	// state restoration would also keep a record of each window.
	objc.Msg(w, "setRestorable:", false)

	return w
}

// WindowCloseHandlers decide and observe a window's close.
type WindowCloseHandlers struct {
	// ShouldClose answers windowShouldClose: (the close button, ⌘W,
	// performClose:); false keeps the window open.
	ShouldClose func() bool
	// WillClose runs in windowWillClose:, once the close is decided.
	WillClose func()
}

var (
	windowDelegates     objc.Registry[WindowCloseHandlers]
	windowDelegateClass = objc.LazyClass("BQUIWindowDelegate", "NSObject", []string{"NSWindowDelegate"}, func() []objc.Method {
		return []objc.Method{
			{Sel: "windowShouldClose:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) bool {
				h, ok := windowDelegates.Get(self)

				return !ok || h.ShouldClose == nil || h.ShouldClose()
			}},
			{Sel: "windowWillClose:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				if h, ok := windowDelegates.Get(self); ok && h.WillClose != nil {
					h.WillClose()
				}
			}},
		}
	})
)

// SetWindowCloseHandlers makes h window's delegate for closing; the window
// keeps the delegate.
func SetWindowCloseHandlers(window objc.ID, h WindowCloseHandlers) {
	del := objc.Msg(objc.Msg(windowDelegateClass(), "alloc"), "init")
	windowDelegates.Bind(del, h)
	objc.Msg(window, "setDelegate:", objc.Own(window, del))
}

// KeyEvent is a key-down event offered to a window's key-equivalent or
// key-down filter handler.
type KeyEvent struct {
	Chars     string // charactersIgnoringModifiers (carries Shift: "T", ">")
	Unshifted string // the same key without Shift; set only with Shift down
	Flags     uint64 // NSEventModifierFlags
	KeyCode   uint16 // hardware virtual key code (NSEvent.keyCode)
	Repeat    bool   // an auto-repeat of a held key
}

const modifierMaskAll uint64 = 0xffff0000

// keyHandlers maps windows to their key-equivalent handlers.
var keyHandlers objc.Registry[func(KeyEvent) bool]

// keyDownFilters maps windows to optional sendEvent: key-down filters.
var keyDownFilters objc.Registry[func(KeyEvent) bool]

var (
	textInputClientProto        *pobjc.Protocol
	textInputClientProtoChecked bool
)

type firstResponderHook struct {
	allow func(responder objc.ID) bool
	after func()
}

// firstResponderHooks maps windows to optional makeFirstResponder: guards and observers.
var firstResponderHooks objc.Registry[firstResponderHook]

// windowClass is NSWindow with Go performKeyEquivalent:, sendEvent:, and
// makeFirstResponder: overrides. AppKit calls performKeyEquivalent: for
// Command, Control and function keys before the first responder (the WKWebView,
// a text field) and before the main menu. sendEvent: offers key-down events to
// an optional keyDownFilters handler before AppKit dispatches them. The main
// window is KVO-observed, which isa-swizzles it to a runtime subclass, so the
// overrides call NSWindow's implementation by name (objc.SendSuperOf /
// objc.SendSuperIDs).
var windowClass = objc.LazyClass("BQUIWindow", "NSWindow", nil, func() []objc.Method {
	return []objc.Method{
		{Sel: "performKeyEquivalent:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) bool {
			if h, ok := keyHandlers.Get(self); ok && handleKeyEquivalent(self, event, h) {
				return true
			}

			return objc.SendSuperOf[bool](self, objc.Cls("NSWindow"), cmd, event)
		}},
		{Sel: "sendEvent:", Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
			if event != objc.Nil && objc.Send[uint64](event, "type") == EventKeyDown {
				if h, ok := keyDownFilters.Get(self); ok && handleKeyDownFilter(self, event, h) {
					return
				}
			}

			objc.SendSuperIDs(self, objc.Cls("NSWindow"), cmd, event)
		}},
		{Sel: "makeFirstResponder:", Fn: func(self objc.ID, cmd objc.SEL, responder objc.ID) bool {
			h, hasHook := firstResponderHooks.Get(self)
			if hasHook && h.allow != nil && !h.allow(responder) {
				return false
			}

			ok := objc.SendSuperOf[bool](self, objc.Cls("NSWindow"), cmd, responder)
			if ok {
				revealInHScroll(responder)
			}

			if ok && hasHook && h.after != nil {
				h.after()
			}

			return ok
		}},
	}
})

func buildKeyEvent(event objc.ID) KeyEvent {
	flags := objc.Send[uint64](event, "modifierFlags")
	ev := KeyEvent{
		Chars:   objc.GoString(objc.Msg(event, "charactersIgnoringModifiers")),
		Flags:   flags,
		KeyCode: objc.Send[uint16](event, "keyCode"),
		Repeat:  objc.Send[bool](event, "isARepeat"),
	}

	if flags&ModShift != 0 {
		ev.Unshifted = objc.GoString(objc.Msg(event, "charactersByApplyingModifiers:", flags&modifierMaskAll&^ModShift))
	}

	return ev
}

func handleKeyEquivalent(window, event objc.ID, h func(KeyEvent) bool) bool {
	if objc.Send[uint64](event, "type") != EventKeyDown || !objc.Send[bool](window, "isKeyWindow") {
		return false
	}

	return h(buildKeyEvent(event))
}

func hasMarkedText(fr objc.ID) bool {
	if fr == objc.Nil {
		return false
	}

	if !textInputClientProtoChecked {
		textInputClientProto = pobjc.GetProtocol("NSTextInputClient")
		textInputClientProtoChecked = true
	}

	if textInputClientProto != nil {
		if !objc.Send[bool](fr, "conformsToProtocol:", objc.ID(uintptr(unsafe.Pointer(textInputClientProto)))) {
			return false
		}
	}

	return objc.RespondsTo(fr, "hasMarkedText") && objc.Send[bool](fr, "hasMarkedText")
}

func handleKeyDownFilter(window, event objc.ID, h func(KeyEvent) bool) bool {
	if !objc.Send[bool](window, "isKeyWindow") || objc.Msg(window, "attachedSheet") != objc.Nil {
		return false
	}

	if hasMarkedText(objc.Msg(window, "firstResponder")) {
		return false
	}

	return h(buildKeyEvent(event))
}

// SetKeyEquivalentHandler has a window made by NewWindow offer key-down
// key equivalents to h first, while the window is key. h returns true when
// it consumed the event; otherwise AppKit handles it as usual (the focused
// view, then the menus). Other windows keep the menus only.
func SetKeyEquivalentHandler(window objc.ID, h func(KeyEvent) bool) {
	keyHandlers.Bind(window, h)
}

// SetKeyDownFilter installs a key-down filter on a window made by NewWindow.
// While installed, BQUIWindow.sendEvent: offers key-down events to h when the
// window is key, has no attached sheet, and the first responder is not in an
// active IME composition (hasMarkedText). Passing nil removes the filter.
func SetKeyDownFilter(window objc.ID, h func(KeyEvent) bool) {
	if h == nil {
		keyDownFilters.Delete(window)

		return
	}

	keyDownFilters.Bind(window, h)
}

// SetFirstResponderHook installs optional makeFirstResponder: allow/after
// callbacks on a window made by NewWindow. Pass nil callbacks to remove it.
func SetFirstResponderHook(window objc.ID, allow func(responder objc.ID) bool, after func()) {
	if allow == nil && after == nil {
		firstResponderHooks.Delete(window)

		return
	}

	firstResponderHooks.Bind(window, firstResponderHook{allow: allow, after: after})
}

// SetToolbarToolTip sets the tooltip of a window's toolbar item.
func SetToolbarToolTip(window objc.ID, id, tip string) {
	tb := objc.Msg(window, "toolbar")
	if tb == objc.Nil {
		return
	}

	for _, it := range objc.ArrayItems(objc.Msg(tb, "items")) {
		if objc.GoString(objc.Msg(it, "itemIdentifier")) == id {
			objc.Msg(it, "setToolTip:", nsString(tip))
		}
	}
}

// ToolbarToolTip returns the tooltip of a window's toolbar item (tests and
// smoke checks).
func ToolbarToolTip(window objc.ID, id string) string {
	tb := objc.Msg(window, "toolbar")
	if tb == objc.Nil {
		return ""
	}

	for _, it := range objc.ArrayItems(objc.Msg(tb, "items")) {
		if objc.GoString(objc.Msg(it, "itemIdentifier")) == id {
			return objc.GoString(objc.Msg(it, "toolTip"))
		}
	}

	return ""
}

// ToolbarItemKind selects how a toolbar item is built.
type ToolbarItemKind int

// Toolbar item kinds.
const (
	ToolbarButton ToolbarItemKind = iota
	ToolbarCustomView
	ToolbarSearch
	ToolbarFlexibleSpace
	ToolbarToggleSidebar
	ToolbarSidebarSeparator
	ToolbarToggleInspector
	ToolbarInspectorSeparator
)

// Toolbar item visibility priorities.
const (
	ToolbarVisibilityLow  int64 = -1000
	ToolbarVisibilityHigh int64 = 1000
)

// ToolbarItem describes one toolbar item.
type ToolbarItem struct {
	ID                 string // required for Button/CustomView/Search
	Kind               ToolbarItemKind
	Label              string
	Symbol             string // SF Symbol name for buttons
	ToolTip            string
	View               objc.ID // for ToolbarCustomView
	VisibilityPriority int64
	Run                func()
	// Enabled, if set with Run, enables the button while it returns true.
	// AppKit calls it on every validation pass: read cached state only.
	// After a change without a user event, call ValidateToolbar.
	Enabled func() bool

	item objc.ID
}

type toolbarState struct {
	ids   []objc.ID
	items map[string]*ToolbarItem
}

var (
	toolbars          objc.Registry[*toolbarState]
	toolbarDelegateCl = objc.LazyClass("BQUIToolbarDelegate", "NSObject", []string{"NSToolbarDelegate"}, func() []objc.Method {
		identifiers := func(self objc.ID, _ objc.SEL, _ objc.ID) objc.ID {
			st, ok := toolbars.Get(self)
			if !ok {
				return objc.Array()
			}

			return objc.Array(st.ids...)
		}

		return []objc.Method{
			{Sel: "toolbarDefaultItemIdentifiers:", Fn: identifiers},
			{Sel: "toolbarAllowedItemIdentifiers:", Fn: identifiers},
			{
				Sel: "toolbar:itemForItemIdentifier:willBeInsertedIntoToolbar:",
				Fn: func(self objc.ID, _ objc.SEL, _, ident objc.ID, _ bool) objc.ID {
					st, ok := toolbars.Get(self)
					if !ok {
						return objc.Nil
					}

					if it, ok := st.items[objc.GoString(ident)]; ok {
						return it.item
					}

					return objc.Nil
				},
			},
		}
	})
)

// DetachContent takes a closed window's content view controller, content
// view and toolbar away from it, so they and everything under them go now:
// AppKit may keep a closed window object itself for a while (seen in the
// VM after windows close in quick succession), but then only an empty
// one.
func DetachContent(window objc.ID) {
	keyHandlers.Delete(window)
	keyDownFilters.Delete(window)
	firstResponderHooks.Delete(window)

	if del := objc.Msg(window, "delegate"); del != objc.Nil {
		windowDelegates.Delete(del)
		objc.Msg(window, "setDelegate:", objc.Nil)
	}

	objc.Msg(window, "setContentViewController:", objc.Nil)
	objc.Msg(window, "setContentView:", NewView())
	objc.Msg(window, "setToolbar:", objc.Nil)
}

// SetToolbar installs a unified, icon-only toolbar on window.
func SetToolbar(window objc.ID, identifier string, items []*ToolbarItem) {
	// The window keeps the toolbar, and the toolbar keeps its delegate,
	// items and identifiers: they all go with the window.
	tb := objc.Msg(objc.Msg(objc.Cls("NSToolbar"), "alloc"), "initWithIdentifier:", nsString(identifier))
	st := &toolbarState{items: make(map[string]*ToolbarItem)}

	for _, it := range items {
		ident := toolbarIdentifier(it)
		st.ids = append(st.ids, ident)

		if !systemToolbarItem(it.Kind) {
			objc.Own(tb, ident) // toolbarIdentifier retained it
		}

		if it.item = buildToolbarItem(it, ident); it.item != objc.Nil {
			st.items[it.ID] = it
			objc.Own(tb, it.item)
		}
	}

	del := objc.Msg(objc.Msg(toolbarDelegateCl(), "alloc"), "init")
	toolbars.Bind(del, st)

	objc.Msg(tb, "setDelegate:", objc.Own(tb, del))
	objc.Msg(tb, "setDisplayMode:", toolbarDisplayIconOnly)
	objc.Msg(tb, "setAllowsUserCustomization:", false)
	objc.Msg(window, "setToolbar:", tb)
	objc.Release(tb)
	objc.Msg(window, "setToolbarStyle:", windowToolbarStyleUnified)
}

// systemToolbarItem reports whether AppKit makes items of kind k, under
// an identifier constant of its own.
func systemToolbarItem(k ToolbarItemKind) bool {
	switch k {
	case ToolbarFlexibleSpace, ToolbarToggleSidebar, ToolbarSidebarSeparator,
		ToolbarToggleInspector, ToolbarInspectorSeparator:
		return true
	case ToolbarButton, ToolbarCustomView, ToolbarSearch:
	}

	return false
}

func toolbarIdentifier(it *ToolbarItem) objc.ID {
	switch it.Kind {
	case ToolbarFlexibleSpace:
		return constant("NSToolbarFlexibleSpaceItemIdentifier", "NSToolbarFlexibleSpaceItem")
	case ToolbarToggleSidebar:
		return constant("NSToolbarToggleSidebarItemIdentifier", "NSToolbarToggleSidebarItem")
	case ToolbarSidebarSeparator:
		return constant("NSToolbarSidebarTrackingSeparatorItemIdentifier", "NSToolbarSidebarTrackingSeparatorItemIdentifier")
	case ToolbarToggleInspector:
		return constant("NSToolbarToggleInspectorItemIdentifier", "NSToolbarToggleInspectorItem")
	case ToolbarInspectorSeparator:
		return constant("NSToolbarInspectorTrackingSeparatorItemIdentifier", "NSToolbarInspectorTrackingSeparatorItemIdentifier")
	case ToolbarButton, ToolbarCustomView, ToolbarSearch:
	}

	return objc.Retain(nsString(it.ID))
}

func buildToolbarItem(it *ToolbarItem, ident objc.ID) objc.ID {
	var item objc.ID

	switch it.Kind {
	case ToolbarButton:
		item = objc.Msg(objc.Msg(objc.Cls("NSToolbarItem"), "alloc"), "initWithItemIdentifier:", ident)
		objc.Msg(item, "setBordered:", true)

		if it.Symbol != "" {
			objc.Msg(item, "setImage:", SymbolImage(it.Symbol, it.Label))
		}
	case ToolbarCustomView:
		item = objc.Msg(objc.Msg(objc.Cls("NSToolbarItem"), "alloc"), "initWithItemIdentifier:", ident)
		objc.Msg(item, "setView:", it.View)
	case ToolbarSearch:
		item = objc.Msg(objc.Msg(objc.Cls("NSSearchToolbarItem"), "alloc"), "initWithItemIdentifier:", ident)
	default:
		return objc.Nil // system items are created by AppKit
	}

	objc.Msg(item, "setLabel:", nsString(it.Label))
	objc.Msg(item, "setPaletteLabel:", nsString(it.Label))

	if it.ToolTip != "" {
		objc.Msg(item, "setToolTip:", nsString(it.ToolTip))
	}

	if it.VisibilityPriority != 0 {
		objc.Msg(item, "setVisibilityPriority:", it.VisibilityPriority)
	}

	if it.Run != nil {
		run := it.Run
		target := objc.NewTarget
		if it.Enabled != nil {
			enabled := it.Enabled
			target = func(fn func(objc.ID)) objc.ID { return newCommandTarget(fn, enabled, nil) }
		}

		objc.Msg(item, "setTarget:", objc.Own(item, target(func(objc.ID) { run() })))
		objc.Msg(item, "setAction:", objc.Sel(objc.ActionSelector))
	}

	return item
}

// NewSearchPanel creates a transient key panel belonging to an editor.
// AppKit leaves transient panels out of window restoration and the Window menu.
func NewSearchPanel(title string, frame Rect) objc.ID {
	style := WindowStyleTitled | WindowStyleClosable | WindowStyleResizable
	panel := objc.Msg(objc.Msg(objc.Cls("NSPanel"), "alloc"), "initWithContentRect:styleMask:backing:defer:", frame, style, backingStoreBuffered, false)
	objc.Msg(panel, "setTitle:", nsString(title))
	objc.Msg(panel, "setReleasedWhenClosed:", false)
	objc.Msg(panel, "setRestorable:", false)
	objc.Msg(panel, "setExcludedFromWindowsMenu:", true)
	objc.Msg(panel, "setAnimationBehavior:", int64(2)) // NSWindowAnimationBehaviorNone
	return panel
}
