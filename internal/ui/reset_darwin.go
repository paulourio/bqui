//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// ConfirmResetLayout asks before resetting the layout (View menu).
func (s *Shell) ConfirmResetLayout() {
	if appkit.Confirm("Reset the layout and saved state?",
		"Panes, tabs, split sizes, text sizes, tree expansion, the editor scroll of each query and the last results go back to "+
			"their defaults. Your queries, run history and settings are kept.",
		"Reset", "Cancel") != appkit.AlertFirst {
		return
	}

	s.ResetLayout()
}

// ResetLayout forgets the saved layout and view states and applies the
// default layout now.
func (s *Shell) ResetLayout() {
	if err := s.State.Reset(); err != nil {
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
	s.Workbooks.resetTableFolds()
	s.Explorer.Outline.Collapse(0, true)
	s.Explorer.Model.ResetExpansion()
	s.Inspector.wantSeg = segSchema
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
	s.status("Layout reset.")
}
