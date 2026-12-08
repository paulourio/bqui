//go:build darwin

package appkit

import (
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/objc"
)

// Where a toolbar toggle test puts the window's first responder.
const (
	focusWindow     = "window"
	focusInSplit    = "view in split"
	focusOutOfSplit = "view outside split"
)

// toggleWindow is a window whose content is a split view controller
// (sidebar, content, inspector), wrapped in a RootViewController when
// wrapped is set. inSplit and outSplit are text views inside the split's
// content pane and, under the root controller, beside the split (as a
// focusable status bar control would be).
type toggleWindow struct {
	win, split, root, inSplit, outSplit objc.ID
}

func newToggleWindow(name string, wrapped bool) toggleWindow {
	var w toggleWindow

	textView := func(width, height float64) objc.ID {
		return objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSTextView"), "alloc"), "initWithFrame:", MakeRect(0, 0, width, height)), "autorelease")
	}

	w.win = NewWindow(name, MakeRect(100, 100, 900, 500))

	content := NewView()
	w.inSplit = textView(200, 100)
	objc.Msg(content, "addSubview:", w.inSplit)

	pane := func() objc.ID { return ViewController(NewView()) }
	w.split = SplitViewController(true, "", []SplitItem{
		{Kind: SplitSidebar, Controller: pane(), MinThickness: 150},
		{Kind: SplitContent, Controller: ViewController(content), MinThickness: 300},
		{Kind: SplitInspector, Controller: pane(), MinThickness: 200},
	})

	top := w.split

	if wrapped {
		root := NewView()
		AddFilling(root, objc.Msg(w.split, "view"), 30)
		w.outSplit = textView(200, 20)
		objc.Msg(root, "addSubview:", w.outSplit)
		w.root = RootViewController(root, w.split)
		top = w.root
	}

	objc.Msg(w.win, "setContentViewController:", top)
	// Toolbars that share an identifier share their items' state, so each
	// window gets its own.
	SetToolbar(w.win, "BQUIToolbarToggleTest-"+strings.ReplaceAll(name, " ", "-"), []*ToolbarItem{
		{Kind: ToolbarToggleSidebar},
		{Kind: ToolbarSidebarSeparator},
		{Kind: ToolbarFlexibleSpace},
		{Kind: ToolbarInspectorSeparator},
		{Kind: ToolbarToggleInspector},
	})

	return w
}

func (w toggleWindow) focus(where string) {
	switch where {
	case focusInSplit:
		objc.Msg(w.win, "makeFirstResponder:", w.inSplit)
	case focusOutOfSplit:
		objc.Msg(w.win, "makeFirstResponder:", w.outSplit)
	default:
		objc.Msg(w.win, "makeFirstResponder:", objc.Nil)
	}
}

// toggleItems returns the window's toolbar items that have an action (the
// system sidebar and inspector toggles) by identifier.
func toggleItems(win objc.ID) map[string]objc.ID {
	items := map[string]objc.ID{}

	for _, it := range objc.ArrayItems(objc.Msg(objc.Msg(win, "toolbar"), "items")) {
		if objc.Send[objc.SEL](it, "action") != 0 {
			items[objc.GoString(objc.Msg(it, "itemIdentifier"))] = it
		}
	}

	return items
}

// toggleLook is what a toggle shows: its button's size, its tooltip and
// whether it is enabled.
type toggleLook struct {
	width, height float64
	tip           string
	enabled       bool
}

func toggleLooks(win objc.ID) map[string]toggleLook {
	looks := map[string]toggleLook{}

	for id, it := range toggleItems(win) {
		b := ViewBounds(objc.Msg(it, "view"))
		looks[id] = toggleLook{
			width: b.Size.Width, height: b.Size.Height,
			tip: objc.GoString(objc.Msg(it, "toolTip")), enabled: objc.Send[bool](it, "isEnabled"),
		}
	}

	return looks
}

// settleRunLoop runs the main run loop for a moment, in short steps, so
// AppKit's own toolbar validation and layout run as they do in the app.
func settleRunLoop(t *testing.T) {
	t.Helper()

	for deadline := time.Now().Add(500 * time.Millisecond); time.Now().Before(deadline); {
		onMain(t, func() {
			objc.Msg(objc.Msg(objc.Cls("NSRunLoop"), "currentRunLoop"), "runUntilDate:",
				objc.Msg(objc.Cls("NSDate"), "dateWithTimeIntervalSinceNow:", 0.05))
		})
	}
}

// countSetTitle counts -setTitle: on toolbar items of the given classes,
// one counter per distinct implementation (a toggle's class may override
// NSToolbarItem's setter, or inherit it).
func countSetTitle(classes []string) []*methodCounter {
	var counters []*methodCounter

	seen := map[uintptr]bool{}

	for _, cls := range classes {
		m, _, _ := purego.SyscallN(runtimeFn("class_getInstanceMethod"), uintptr(objc.Cls(cls)), uintptr(objc.Sel("setTitle:")))
		if m == 0 || seen[m] {
			continue
		}

		seen[m] = true

		counters = append(counters, countMethod(cls, "setTitle:", objc.Nil))
	}

	return counters
}

// toggleRun is what one window's toggles showed with the inspector open,
// then collapsed, and how many titles they were given meanwhile. Under a
// root controller, menuStyle holds what its validateUserInterfaceItem:
// answered for each toggle when called directly.
type toggleRun struct {
	open, collapsed map[string]toggleLook
	menuStyle       map[string]bool
	setTitles       int
	setters         string
}

// runToggleWindow shows a window, puts the first responder where focus
// says, validates the toolbar, collapses the inspector and validates
// again, and records what the toggles showed after each step. Under a
// root controller it then validates each toggle through the root's
// validateUserInterfaceItem: as well, the path AppKit took before the
// root controller answered validateToolbarItem:. The window is not made
// key: AppKit validates its toolbar against its own responder chain all
// the same, and activating the test process would take the front from
// other sessions' smoke runs on the test Mac.
func runToggleWindow(t *testing.T, name string, wrapped bool, focus string) toggleRun {
	t.Helper()

	var (
		w        toggleWindow
		run      toggleRun
		counters []*methodCounter
	)

	validate := func() {
		onMain(t, func() {
			w.focus(focus)
			objc.Msg(objc.Msg(w.win, "toolbar"), "validateVisibleItems")
		})
		settleRunLoop(t)
	}

	look := func() map[string]toggleLook {
		var looks map[string]toggleLook

		onMain(t, func() {
			objc.Msg(objc.Msg(objc.Msg(w.win, "contentView"), "superview"), "layoutSubtreeIfNeeded")
			looks = toggleLooks(w.win)
		})

		return looks
	}

	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		w = newToggleWindow(name, wrapped)

		classes := []string{"NSToolbarItem"}
		for _, it := range toggleItems(w.win) {
			classes = append(classes, objc.GoString(objc.Msg(objc.Msg(it, "class"), "description")))
		}

		counters = countSetTitle(classes)

		objc.Msg(w.win, "makeKeyAndOrderFront:", objc.Nil)
		w.focus(focus)
	})

	defer onMain(t, func() {
		for _, c := range counters {
			c.restore()
		}

		objc.Msg(w.win, "orderOut:", objc.Nil)
		objc.Msg(w.win, "close")
	})

	settleRunLoop(t)
	validate()
	run.open = look()

	onMain(t, func() { objc.Msg(w.split, "toggleInspector:", objc.Nil) })
	settleRunLoop(t)
	validate()
	run.collapsed = look()

	if wrapped {
		onMain(t, func() {
			run.menuStyle = map[string]bool{}

			for id, it := range toggleItems(w.win) {
				run.menuStyle[id] = objc.Send[bool](w.root, "validateUserInterfaceItem:", it)
			}
		})
	}

	var setters []string

	for _, c := range counters {
		run.setTitles += c.count()

		if names := c.classNames(); names != "" {
			setters = append(setters, names)
		}
	}

	run.setters = strings.Join(setters, ",")

	return run
}

// The system toolbar toggles draw only their icon, and validate to
// AppKit's Show/Hide tooltip, wherever the first responder is: in the
// split, outside it under a RootViewController, or the window itself.
// Their title getter returns "Button" (their button's default title) and a
// toolbar draws an item's title inside its button: the root controller
// once drew "Button" (before that "Hide Inspector") over the icon by
// validating them the way the split view controller validates menu items.
func TestToolbarTogglesDrawNoTitle(t *testing.T) {
	ref := runToggleWindow(t, "reference", false, focusWindow)
	if len(ref.open) != 2 {
		t.Fatalf("toolbar items with an action: %v, want the two toggles", ref.open)
	}

	const inspector = "NSToolbarToggleInspectorItem"
	if ref.open[inspector].tip == ref.collapsed[inspector].tip {
		t.Fatalf("reference inspector toggle tooltip %q open and collapsed: the toolbar did not validate", ref.open[inspector].tip)
	}

	for _, tc := range []struct {
		wrapped bool
		focus   string
	}{
		{false, focusWindow},
		{false, focusInSplit},
		{true, focusWindow},
		{true, focusInSplit},
		{true, focusOutOfSplit},
	} {
		name := tc.focus
		if tc.wrapped {
			name = "root controller, " + name
		}

		t.Run(name, func(t *testing.T) {
			got := ref
			if tc.wrapped || tc.focus != focusWindow {
				got = runToggleWindow(t, name, tc.wrapped, tc.focus)
			}

			for id, ok := range got.menuStyle {
				if !ok {
					t.Errorf("%s: the root controller's validateUserInterfaceItem: disabled it", id)
				}
			}

			if got.setTitles != 0 {
				t.Errorf("toggles got %d setTitle: calls (%s), want none", got.setTitles, got.setters)
			}

			for _, s := range []struct {
				state     string
				got, want map[string]toggleLook
			}{
				{"inspector open", got.open, ref.open},
				{"inspector collapsed", got.collapsed, ref.collapsed},
			} {
				for id, want := range s.want {
					l := s.got[id]
					// An icon-only toggle is about as wide as it is tall, with a
					// few points of bezel: 34x28 for the sidebar and 40x36 for
					// the inspector on macOS 26, 36x36 on macOS 27. A drawn
					// title adds far more than the 8 points allowed here.
					if l.height == 0 || l.width > l.height+8 {
						t.Errorf("%s, %s: button %gx%g, want an icon-only button at most %g wide", s.state, id, l.width, l.height, l.height+8)
					}

					if !l.enabled {
						t.Errorf("%s, %s: disabled", s.state, id)
					}

					if l.tip != want.tip {
						t.Errorf("%s, %s: tooltip %q, want %q as without the root controller", s.state, id, l.tip, want.tip)
					}
				}
			}
		})
	}
}
