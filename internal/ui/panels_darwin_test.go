//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// The inspector can grow past its old 720 pt maximum, and the editor and
// results collapse and come back, never leaving the window without them
// and the inspector both.
func TestPanelsWiderAndContentCollapse(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	onMain(t, func() {
		objc.Msg(s.Window, "setContentSize:", appkit.Size{Width: 1800, Height: 800})
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
		s.SetSplitPositions(400, 1000)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		if _, w := s.SplitPositions(); w < 990 {
			t.Errorf("inspector is %.0f pt wide, want 1000 (an inspector's default maximum is 270)", w)
		}

		if s.ContentCollapsed() {
			t.Fatal("control: content collapsed at launch")
		}

		// What a divider drag past the minimum asks the controller.
		sv := objc.Msg(s.Split, "splitView")
		panes := objc.ArrayItems(objc.Msg(sv, "arrangedSubviews"))
		canCollapse := func(i int) bool { return objc.Send[bool](s.Split, "splitView:canCollapseSubview:", sv, panes[i]) }

		if !canCollapse(contentItem) || !canCollapse(inspectorItem) {
			t.Errorf("drag collapse: content %v, inspector %v", canCollapse(contentItem), canCollapse(inspectorItem))
		}

		s.ToggleContent()

		if !s.ContentCollapsed() || s.paneCollapsed(inspectorItem) {
			t.Errorf("toggle: content collapsed %v, inspector collapsed %v", s.ContentCollapsed(), s.paneCollapsed(inspectorItem))
		}

		if sp := s.currentSplits(); !sp.ContentCollapsed {
			t.Error("the layout does not record the collapsed content")
		}

		s.ToggleContent()

		if s.ContentCollapsed() {
			t.Error("toggle again: content still collapsed")
		}

		// Collapsing the inspector while the content is collapsed shows
		// the content again.
		s.ToggleContent()
		s.setPaneCollapsed(inspectorItem, true)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
	})

	waitMain(t, "content shown again", func() bool { return !s.ContentCollapsed() })
}

// The View menu's Editor and Results item reads Hide while they show and
// Show while they are collapsed, through the menu's own validation.
func TestToggleContentTitle(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	onMain(t, func() {
		title := func() string {
			t.Helper()

			st, ok := appkit.MenuItemByID(s.NSApp, "bqui.toggleContent")
			if !ok {
				t.Fatal("no bqui.toggleContent menu item")
			}

			return st.Title
		}

		if got := title(); got != "Hide Editor and Results" {
			t.Errorf("shown: %q", got)
		}

		s.ToggleContent()

		if got := title(); got != "Show Editor and Results" {
			t.Errorf("collapsed: %q", got)
		}

		s.ToggleContent()

		if got := title(); got != "Hide Editor and Results" {
			t.Errorf("shown again: %q", got)
		}

		if got := paneTitle("Sidebar", true); got != "Show Sidebar" {
			t.Errorf("paneTitle = %q", got)
		}
	})
}
