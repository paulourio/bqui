//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// resetInterfaceTitle names the command in the app menu and in messages.
const resetInterfaceTitle = "Reset Interface to Defaults…"

// ConfirmResetLayout asks before returning the interface to its defaults
// (bqui menu).
func (s *Shell) ConfirmResetLayout() {
	if appkit.Confirm("Reset the interface to its defaults?",
		"The window size, pane sizes, text sizes, column widths, tree expansion and the editor scroll of other queries "+
			"go back to their defaults. The open query, its results and the inspector stay as they are. Your queries, "+
			"run history and settings are kept.",
		"Reset", "Cancel") != appkit.AlertFirst {
		return
	}

	s.ResetLayout()
}

// ResetLayout returns the interface to its defaults now, keeping the open
// query, the results shown and the inspector (app.State.ResetInterface).
func (s *Shell) ResetLayout() {
	if err := s.State.ResetInterface(s.Workspace.FileID()); err != nil {
		s.status("✕ Reset failed: " + err.Error())

		return
	}

	objc.Msg(s.Window, "setContentSize:", appkit.Size{Width: defaultWidth, Height: defaultHeight})
	objc.Msg(s.Window, "center")

	for _, it := range []objc.ID{s.Split, s.contentSplit} {
		items := objc.Msg(it, "splitViewItems")
		for i := range objc.Send[uint64](items, "count") {
			objc.Msg(objc.Msg(items, "objectAtIndex:", i), "setCollapsed:", false)
		}
	}

	s.applyDefaultSplits()

	s.Workbooks.collapsed, s.Workbooks.jobsCollapsed = nil, false
	s.Explorer.Outline.Collapse(0, true)
	s.Explorer.Model.ResetExpansion()
	s.Inspector.schema.SetColumnOrder(schemaColumnIDs)
	s.zoom = app.Zoom{}
	s.applyZoom()

	// Columns sized by hand fit their content again.
	for _, t := range []*appkit.Table{s.Results.Table, s.Inspector.preview.Table, s.History.Table, s.Runs.Table} {
		t.ResetColumnWidths()
	}

	s.Inspector.schema.ResetUserSizes()
	s.Inspector.fitSchemaColumns(true)

	s.SelectSidebar(SidebarExplorer)
	s.SelectTab(TabResults)
	s.status("Interface reset to its defaults.")
}
