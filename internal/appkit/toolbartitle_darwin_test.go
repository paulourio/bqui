//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// toggleTitles validates the toolbar of a window whose content is a split
// view controller (sidebar, content, inspector), wrapped in a
// RootViewController when wrapped is true, and returns the title of each
// item that has an action: the system sidebar and inspector toggles.
func toggleTitles(t *testing.T, wrapped bool) map[string]string {
	t.Helper()

	titles := map[string]string{}

	onMain(t, func() {
		objc.Msg(objc.Cls("NSApplication"), "sharedApplication")

		win := NewWindow("toolbar-title-test", MakeRect(0, 0, 900, 500))
		defer objc.Msg(win, "close")

		pane := func() objc.ID { return ViewController(NewView()) }
		split := SplitViewController(true, "", []SplitItem{
			{Kind: SplitSidebar, Controller: pane(), MinThickness: 150},
			{Kind: SplitContent, Controller: pane(), MinThickness: 300},
			{Kind: SplitInspector, Controller: pane(), MinThickness: 200},
		})

		content := split
		if wrapped {
			root := NewView()
			splitView := objc.Msg(split, "view")
			AddFilling(root, splitView, 0)
			content = RootViewController(root, split)
		}

		objc.Msg(win, "setContentViewController:", content)
		SetToolbar(win, "BQUIToolbarTitleTest", []*ToolbarItem{
			{Kind: ToolbarToggleSidebar},
			{Kind: ToolbarSidebarSeparator},
			{Kind: ToolbarFlexibleSpace},
			{Kind: ToolbarInspectorSeparator},
			{Kind: ToolbarToggleInspector},
		})

		tb := objc.Msg(win, "toolbar")
		objc.Msg(tb, "validateVisibleItems")

		for _, it := range objc.ArrayItems(objc.Msg(tb, "items")) {
			if objc.Send[objc.SEL](it, "action") == 0 {
				continue
			}

			titles[objc.GoString(objc.Msg(it, "itemIdentifier"))] = objc.GoString(objc.Msg(it, "title"))
		}
	})

	return titles
}

// The system toggles keep AppKit's own title after validation through a
// RootViewController, as they do with the split view controller as the
// window's content. A toolbar item draws its title inside its button: the
// menu-style "Hide Inspector" the split view controller gives validated
// items was written over the inspector toggle's icon.
func TestToolbarTogglesKeepTheirTitle(t *testing.T) {
	direct, wrapped := toggleTitles(t, false), toggleTitles(t, true)
	if len(wrapped) != 2 {
		t.Fatalf("toolbar items with an action: %q, want the two toggles", wrapped)
	}

	for id, title := range wrapped {
		if title != direct[id] || title == "Hide Inspector" || title == "Show Inspector" {
			t.Errorf("%s: title %q after validation, want %q as without the root controller", id, title, direct[id])
		}
	}
}
