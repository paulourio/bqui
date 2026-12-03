//go:build darwin

package appkit

import (
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/objc"
)

// ViewController wraps view in a plain, autoreleased NSViewController;
// the split view item or parent controller it is given to keeps it.
func ViewController(view objc.ID) objc.ID {
	vc := objc.New("NSViewController")
	objc.Msg(vc, "setView:", view)

	return objc.Msg(vc, "autorelease")
}

// SplitItemKind selects the NSSplitViewItem behavior.
type SplitItemKind int

// Split item kinds.
const (
	SplitContent   SplitItemKind = iota // plain item
	SplitSidebar                        // source-list sidebar (Liquid Glass on macOS 26)
	SplitInspector                      // trailing inspector (macOS 14+)
)

// NoMaxThickness is a SplitItem.MaxThickness with no limit
// (NSSplitViewItemUnspecifiedDimension). A zero MaxThickness keeps
// AppKit's default instead, which for an inspector is 270 pt.
const NoMaxThickness = -1.0

// SplitItem describes one pane of a split view controller.
type SplitItem struct {
	Kind          SplitItemKind
	Controller    objc.ID
	MinThickness  float64
	MaxThickness  float64
	Collapsed     bool
	HoldingWeight float32 // NSLayoutPriority; lower panes give space first
	// DragCollapse lets a divider dragged past MinThickness collapse a
	// plain pane, which sidebars and inspectors already allow; a window
	// resize never collapses it.
	DragCollapse bool
}

// SplitViewController builds an autoreleased NSSplitViewController (its
// parent controller or window keeps it). vertical=true lays the panes side
// by side.
func SplitViewController(vertical bool, autosave string, items []SplitItem) objc.ID {
	svc := objc.Msg(objc.New("NSSplitViewController"), "autorelease")
	sv := objc.Msg(svc, "splitView")
	objc.Msg(sv, "setVertical:", vertical)

	if autosave != "" {
		objc.Msg(sv, "setAutosaveName:", objc.String(autosave))
	}

	for _, it := range items {
		ctor := "splitViewItemWithViewController:"

		switch it.Kind {
		case SplitSidebar:
			ctor = "sidebarWithViewController:"
		case SplitInspector:
			ctor = "inspectorWithViewController:"
		case SplitContent:
		}

		item := objc.Msg(objc.Cls("NSSplitViewItem"), ctor, it.Controller)

		if it.MinThickness > 0 {
			objc.Msg(item, "setMinimumThickness:", it.MinThickness)
		}

		if it.MaxThickness != 0 {
			objc.Msg(item, "setMaximumThickness:", it.MaxThickness)
		}

		if it.HoldingWeight > 0 {
			objc.Msg(item, "setHoldingPriority:", it.HoldingWeight)
		}

		if it.DragCollapse {
			objc.Msg(item, "setCanCollapse:", true)

			if objc.RespondsTo(item, "setCanCollapseFromWindowResize:") { // macOS 14+
				objc.Msg(item, "setCanCollapseFromWindowResize:", false)
			}
		}

		objc.Msg(item, "setCollapsed:", it.Collapsed)
		objc.Msg(svc, "addSplitViewItem:", item)
	}

	return svc
}

// RestoreSplit moves the dividers of an autosaved split view back to the
// positions saved under name. AppKit restores them as soon as the split
// view loads, before the window has its toolbar and final frame, so the
// panes it resizes afterwards drift; applying the saved positions once
// the window is set up keeps them exact. It reports whether positions
// were saved.
func RestoreSplit(splitView objc.ID, name string) bool {
	defaults := objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults")

	saved := objc.Msg(defaults, "arrayForKey:", objc.String(SplitAutosaveKey(name)))
	if saved == objc.Nil {
		return false
	}

	var frames []string
	for _, f := range objc.ArrayItems(saved) {
		frames = append(frames, objc.GoString(f))
	}

	positions, ok := DividerPositions(frames, objc.Send[bool](splitView, "isVertical"))
	if !ok {
		return false
	}

	for i, p := range positions {
		if p >= 0 {
			objc.Msg(splitView, "setPosition:ofDividerAtIndex:", p, int64(i))
		}
	}

	return true
}

// SplitAutosaveFolded reports, for each pane of the NSSplitView autosave
// name, whether it was saved collapsed or hidden (nil when nothing was
// saved). AppKit's autosave restored those itself; bqui reads them once
// to move them into its own layout.
func SplitAutosaveFolded(name string) []bool {
	defaults := objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults")

	saved := objc.Msg(defaults, "arrayForKey:", objc.String(SplitAutosaveKey(name)))
	if saved == objc.Nil {
		return nil
	}

	var out []bool

	for _, f := range objc.ArrayItems(saved) {
		parts := strings.Split(objc.GoString(f), ",")
		folded := false

		for _, flag := range parts[min(4, len(parts)):] {
			folded = folded || strings.TrimSpace(flag) == "YES"
		}

		out = append(out, folded)
	}

	return out
}

// DefaultString reads a string from the user defaults ("" if none).
func DefaultString(key string) string {
	defaults := objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults")

	return objc.GoString(objc.Msg(defaults, "stringForKey:", objc.String(key)))
}

// DividerPositions turns NSSplitView autosave frames ("x, y, w, h,
// collapsed, hidden" per pane) into divider positions; a divider next to
// a collapsed or hidden pane gets -1 (left alone, AppKit restores the
// collapse itself).
func DividerPositions(frames []string, vertical bool) ([]float64, bool) {
	type pane struct {
		end    float64
		folded bool
	}

	panes := make([]pane, 0, len(frames))

	for _, f := range frames {
		parts := strings.Split(f, ",")
		if len(parts) < 4 {
			return nil, false
		}

		var v [4]float64

		for i := range v {
			n, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
			if err != nil {
				return nil, false
			}

			v[i] = n
		}

		folded := false
		for _, flag := range parts[4:] {
			folded = folded || strings.TrimSpace(flag) == "YES"
		}

		end := v[1] + v[3]
		if vertical {
			end = v[0] + v[2]
		}

		panes = append(panes, pane{end: end, folded: folded})
	}

	if len(panes) < 2 {
		return nil, false
	}

	out := make([]float64, len(panes)-1)
	for i := range out {
		out[i] = panes[i].end
		if panes[i].folded || panes[i+1].folded {
			out[i] = -1
		}
	}

	return out, true
}

// rootViewControllerClass forwards Show/Hide Sidebar and Show/Hide Inspector,
// and their validation, to the child that handles them, so they work
// while the first responder sits outside the children (in a status bar,
// say) or is the window itself.
var rootViewControllerClass = objc.LazyClass("BQUIRootViewController", "NSViewController", nil, func() []objc.Method {
	forward := func(name string) objc.Method {
		return objc.Method{Sel: name, Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) {
			for _, child := range objc.ArrayItems(objc.Msg(self, "childViewControllers")) {
				if objc.RespondsTo(child, name) {
					objc.Msg(child, name, sender)

					return
				}
			}
		}}
	}

	// The child that performs an item's action validates it: a menu item
	// through validateUserInterfaceItem: (the split view controller titles
	// it Show/Hide), a toolbar item through validateToolbarItem: (it sets
	// the Show/Hide tooltip and no title). A toolbar draws an item's title
	// inside its button, so the system toggles must never reach the
	// menu-style validation: they would show "Hide Inspector", or the
	// "Button" their title getter returns, over the icon. AppKit prefers
	// validateToolbarItem: for toolbar items; one that still arrives
	// through validateUserInterfaceItem: is routed there too.
	validateWith := func(sel string) objc.Method {
		return objc.Method{Sel: sel, Fn: func(self objc.ID, _ objc.SEL, item objc.ID) bool {
			action := objc.Send[objc.SEL](item, "action")

			childSel := sel
			if objc.Send[bool](item, "isKindOfClass:", objc.Cls("NSToolbarItem")) {
				childSel = "validateToolbarItem:"
			}

			for _, child := range objc.ArrayItems(objc.Msg(self, "childViewControllers")) {
				if objc.Send[bool](child, "respondsToSelector:", action) && objc.RespondsTo(child, childSel) {
					return objc.Send[bool](child, childSel, item)
				}
			}

			return true
		}}
	}

	return []objc.Method{
		forward("toggleSidebar:"), forward("toggleInspector:"),
		validateWith("validateUserInterfaceItem:"), validateWith("validateToolbarItem:"),
	}
})

// RootViewController makes view the content of a window whose panes are
// held by children (for example a split view controller over a status
// bar). The children's views must already be subviews of view. The
// controller is autoreleased: the window it becomes the content of keeps
// it.
func RootViewController(view objc.ID, children ...objc.ID) objc.ID {
	vc := objc.Msg(objc.Msg(objc.Msg(rootViewControllerClass(), "alloc"), "init"), "autorelease")
	objc.Msg(vc, "setView:", view)

	for _, c := range children {
		objc.Msg(vc, "addChildViewController:", c)
	}

	return vc
}
