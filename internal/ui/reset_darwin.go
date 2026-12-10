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
		"Every window's size, pane sizes, text sizes, column widths, result column formats, tree expansion, the editor scroll of other "+
			"queries, chart choices and the chart palette go back to their defaults. Each window's open query, its results and the inspector stay as they are. "+
			"Your queries, run history and settings are kept.",
		"Reset", "Cancel") != appkit.AlertFirst {
		return
	}

	s.ResetLayout()
}

// ResetLayout returns every window's interface to its defaults now,
// keeping each window's open query, the results shown and the inspector
// (app.State.ResetInterface).
func (s *Shell) ResetLayout() {
	open := make([]app.OpenFile, 0, len(s.windows))
	for _, w := range s.windows {
		open = append(open, app.OpenFile{Window: w.id, File: w.Workspace.FileID()})
	}

	// Chart picks stay in the queries' sidecars; the copies kept in
	// memory go, so they are read again.
	s.Workspace.ChartPicks().Reset()

	if err := s.State.ResetInterface(open); err != nil {
		s.fail("Reset failed", err)

		return
	}

	s.resetColumnStyles()

	for _, w := range s.windows {
		w.resetInterface(w == s)
		w.Chart.restyle() // the default palette
	}

	s.status("Interface reset to its defaults.")
}

// resetInterface returns the window's panes, zoom, columns and trees to
// their defaults. Only the window the reset ran from is centered, so the
// others do not all land on the same spot.
func (s *Shell) resetInterface(center bool) {
	objc.Msg(s.Window, "setContentSize:", appkit.Size{Width: defaultWidth, Height: defaultHeight})

	if center {
		objc.Msg(s.Window, "center")
	}

	for _, it := range []objc.ID{s.Split, s.contentSplit} {
		items := objc.Msg(it, "splitViewItems")
		for i := range objc.Send[uint64](items, "count") {
			objc.Msg(objc.Msg(items, "objectAtIndex:", i), "setCollapsed:", false)
		}
	}

	s.applyDefaultSplits()

	s.Workbooks.expanded = nil
	s.Workbooks.lastExpandedDoc = ""
	s.Workbooks.resetTableFolds()
	s.Explorer.Outline.Collapse(0, true)
	s.Explorer.Model.ResetExpansion()
	if s.unified != nil {
		clear(s.unified.open)
		s.unified.Outline.Collapse(0, true)
	}
	s.Inspector.schema.SetColumnOrder(schemaColumnIDs)
	s.zoom = app.Zoom{}
	s.applyZoom()

	// Columns sized by hand fit their content again.
	for _, t := range []*appkit.Table{s.Results.Table, s.Inspector.preview.Table, s.Inspector.parts.pane.Table, s.History.Table, s.Runs.Table} {
		t.ResetColumnWidths()
	}

	s.Inspector.resetColumnFits()
	s.Job.fit.o.ResetUserSizes()
	s.Job.fit.Fit(true)
	s.Plan.fit.o.ResetUserSizes()
	s.Plan.fit.Fit(true)

	s.SelectSidebar(SidebarExplorer)
	s.SelectTab(s.defaultTab())
}
