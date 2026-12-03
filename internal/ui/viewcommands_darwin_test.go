//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// TestViewTabCommands checks the View menu's tab commands: they switch
// the tab, show a collapsed pane first, and follow the tab's enabled
// state.
func TestViewTabCommands(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	onMain(t, func() {
		run := func(id string) {
			t.Helper()

			it, ok := s.keys.commands[id]
			if !ok || it.Run == nil {
				t.Fatalf("no menu item for %s", id)
			}

			it.Run()
		}

		run("bqui.showChart")

		if got := s.tabs.Selected(); got != TabChart {
			t.Errorf("showChart selected tab %d", got)
		}

		if s.CommandEnabled("bqui.showExecutionDetails") || s.CommandEnabled("bqui.showJobInfo") {
			t.Error("job tab commands enabled without a job")
		}

		s.ToggleContent()
		run("bqui.showResults")

		if s.ContentCollapsed() || s.tabs.Selected() != TabResults {
			t.Errorf("showResults: content collapsed %v, tab %d", s.ContentCollapsed(), s.tabs.Selected())
		}

		for _, id := range []string{"bqui.inspectorSchema", "bqui.inspectorDetails", "bqui.inspectorPreview"} {
			if s.CommandEnabled(id) {
				t.Errorf("%s enabled with nothing in the inspector", id)
			}
		}

		s.Inspector.ShowSections("Stage", "", nil) // Details only

		if !s.CommandEnabled("bqui.inspectorDetails") || s.CommandEnabled("bqui.inspectorSchema") {
			t.Errorf("sections: details %v, schema %v", s.CommandEnabled("bqui.inspectorDetails"), s.CommandEnabled("bqui.inspectorSchema"))
		}

		s.setPaneCollapsed(inspectorItem, true)
		run("bqui.inspectorDetails")

		if s.paneCollapsed(inspectorItem) || s.Inspector.seg.Selected() != segDetails {
			t.Errorf("inspectorDetails: collapsed %v, tab %d", s.paneCollapsed(inspectorItem), s.Inspector.seg.Selected())
		}

		run("bqui.showWorkbooks")
		s.setPaneCollapsed(sidebarItem, true)
		run("bqui.showExplorer")

		if s.paneCollapsed(sidebarItem) || s.sideTabs.Selected() != SidebarExplorer {
			t.Errorf("showExplorer: collapsed %v, tab %d", s.paneCollapsed(sidebarItem), s.sideTabs.Selected())
		}
	})
}
