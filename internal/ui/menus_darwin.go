//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// viewMenu is the View menu. The pane items read Show or Hide after the
// pane's state, as in other Mac apps.
func (s *Shell) viewMenu() appkit.Menu {
	cmd, ctrl := appkit.ModCommand, appkit.ModControl

	return appkit.Menu{Title: "View", Items: []appkit.MenuItem{
		// NSSplitViewController retitles these two as it validates them;
		// the titles here are what shows before the first validation.
		{Title: paneTitle("Sidebar", s.paneCollapsed(sidebarItem)), Symbol: "sidebar.left", Action: "toggleSidebar:", Key: "s", Mods: cmd | ctrl},
		{Title: paneTitle("Inspector", s.paneCollapsed(inspectorItem)), Symbol: "sidebar.right", Action: "toggleInspector:", Key: "i", Mods: cmd | ctrl},
		{
			Title: "Hide Editor and Results", Symbol: "rectangle.center.inset.filled", ID: "bqui.toggleContent", Run: s.ToggleContent,
			Retitle: func() string { return paneTitle("Editor and Results", s.ContentCollapsed()) },
		},
		{},
		{Title: "Sidebar", Symbol: "sidebar.left", Submenu: &appkit.Menu{Title: "Sidebar", Items: []appkit.MenuItem{
			{Title: "Explorer", Symbol: "cylinder.split.1x2", ID: "bqui.showExplorer", Run: func() { s.ShowSidebarTab(SidebarExplorer) }},
			{Title: "Folders", Symbol: "folder", ID: "bqui.showWorkbooks", Run: func() { s.ShowSidebarTab(SidebarWorkbooks) }},
		}}},
		{Title: "Bottom Pane", Symbol: "rectangle.bottomhalf.inset.filled", Submenu: &appkit.Menu{Title: "Bottom Pane", Items: []appkit.MenuItem{
			s.bottomTabItem(appkit.MenuItem{Title: "Results", Symbol: "tablecells", ID: "bqui.showResults"}, TabResults),
			s.bottomTabItem(appkit.MenuItem{Title: "JSON", Symbol: "curlybraces", ID: "bqui.showJSON"}, TabJSON),
			s.bottomTabItem(appkit.MenuItem{Title: "Chart", Symbol: "chart.bar", ID: "bqui.showChart"}, TabChart),
			s.bottomTabItem(appkit.MenuItem{Title: "Lineage", Symbol: "arrow.triangle.branch", ID: "bqui.showLineage", Hidden: !s.lineageOn}, TabLineage),
			s.bottomTabItem(appkit.MenuItem{Title: "Diagnostics", Symbol: "exclamationmark.triangle", ID: "bqui.showDiagnostics"}, TabDiags),
			s.bottomTabItem(appkit.MenuItem{Title: "Execution Details", Symbol: "list.bullet.indent", ID: "bqui.showExecutionDetails"}, TabPlan),
			s.bottomTabItem(appkit.MenuItem{Title: "Execution Graph", Symbol: "point.3.connected.trianglepath.dotted", ID: "bqui.showExecutionGraph"}, TabGraph),
			s.bottomTabItem(appkit.MenuItem{Title: "Job Info", Symbol: "info.circle", ID: "bqui.showJobInfo"}, TabJob),
			s.bottomTabItem(appkit.MenuItem{Title: "History", Symbol: "clock.arrow.circlepath", ID: "bqui.showHistory"}, TabHistory),
		}}},
		{Title: "Inspector", Symbol: "sidebar.right", Submenu: &appkit.Menu{Title: "Inspector", Items: []appkit.MenuItem{
			s.inspectorTabItem(appkit.MenuItem{Title: "Schema", Symbol: "list.bullet.rectangle", ID: "bqui.inspectorSchema"}, segSchema),
			s.inspectorTabItem(appkit.MenuItem{Title: "Details", Symbol: "info.circle", ID: "bqui.inspectorDetails"}, segDetails),
			s.inspectorTabItem(appkit.MenuItem{Title: "Preview", Symbol: "eye", ID: "bqui.inspectorPreview"}, segPreview),
			s.inspectorTabItem(appkit.MenuItem{Title: "Partitions", Symbol: "square.split.2x2", ID: "bqui.inspectorPartitions"}, segPartitions),
			{},
			{
				Title: openWindowTitle, Symbol: "macwindow.badge.plus", ID: "bqui.inspectorOpenWindow",
				Run: func() { s.OpenInspectorWindow() }, Enabled: func() bool { return s.Inspector.CanOpenWindow() },
			},
		}}},
		{},
		{Title: "Zoom In", Symbol: "plus.magnifyingglass", ID: "bqui.zoomIn", Run: s.ZoomIn, Enabled: func() bool { return s.zoomEnabled(1) }},
		{Title: "Zoom Out", Symbol: "minus.magnifyingglass", ID: "bqui.zoomOut", Run: s.ZoomOut, Enabled: func() bool { return s.zoomEnabled(-1) }},
		{Title: "Actual Size", Symbol: "1.magnifyingglass", ID: "bqui.actualSize", Run: s.ActualSize, Enabled: func() bool { return s.zoomEnabled(0) }},
		{},
		{Title: "Refresh All Table Metadata", Symbol: "arrow.clockwise", ID: "bqui.refreshAllMetadata", Run: s.RefreshAllMetadata},
		{Title: "Telescope…", Symbol: "magnifyingglass", ID: "bqui.searchEverywhere", Run: s.openPicker},
		{Title: "Re-index the Catalog", Symbol: "magnifyingglass", ID: "bqui.reindexCatalog", Run: s.ReindexCatalog, Enabled: func() bool { return s.opts.Live }},
		{Title: "Vim Hints", Symbol: "character.textbox", ID: "bqui.vimHints", Hidden: !s.vimCfg.Navigation, Run: s.ShowVimHints, Enabled: func() bool {
			return s.vimCfg.Navigation && windowCanShowHints(s.Window)
		}},
		{},
		s.themeMenu(),
		{},
		{Title: "Enter Full Screen", Symbol: "arrow.up.left.and.arrow.down.right", Action: "toggleFullScreen:", Key: "f", Mods: cmd | ctrl},
	}}
}

// The tab commands below show a collapsed pane before they switch its
// tab, and leave the focus where it is. A disabled tab disables its
// command, so its key beeps.

// ShowSidebarTab shows the sidebar on tab i (SidebarExplorer or
// SidebarWorkbooks).
func (s *Shell) ShowSidebarTab(i int) {
	s.setPaneCollapsed(sidebarItem, false)
	s.SelectSidebar(i)
}

// bottomTabItem makes it the View ▸ Bottom Pane item of tab i. The
// caller passes the title, symbol and ID as a literal, where the symbol
// test finds the symbol name.
func (s *Shell) bottomTabItem(it appkit.MenuItem, i int) appkit.MenuItem {
	it.Run = func() { s.ShowBottomTab(i) }
	it.Enabled = func() bool { return s.tabEnabled(i) }

	return it
}

// ShowBottomTab shows the editor and results and switches the bottom
// pane to tab i. History reloads on a repeat visit (ShowHistory).
func (s *Shell) ShowBottomTab(i int) {
	s.setPaneCollapsed(contentItem, false)

	if i == TabHistory {
		s.ShowHistory()

		return
	}

	s.SelectTab(i)
}

// inspectorTabItem makes it the View ▸ Inspector item of tab i, as
// bottomTabItem does.
func (s *Shell) inspectorTabItem(it appkit.MenuItem, i int) appkit.MenuItem {
	it.Run = func() { s.ShowInspectorTab(i) }
	it.Enabled = func() bool { return s.Inspector.TabEnabled(i) }

	return it
}

// ShowInspectorTab shows the inspector and switches it to tab i, as a
// click on the tab does.
func (s *Shell) ShowInspectorTab(i int) {
	s.setPaneCollapsed(inspectorItem, false)
	s.Inspector.SelectSegment(i)
}

// TabEnabled reports whether inspector tab i can be picked: an object
// shows (the tabs are visible) and the tab applies to it.
func (p *InspectorPane) TabEnabled(i int) bool {
	return p.seg != nil && !objc.Send[bool](p.seg.View, "isHidden") && p.seg.Enabled(i)
}

// queryButtonTip is the inspector's Query button tooltip.
const queryButtonTip = "Query in Current Query (⌘-click: Query in New Query)"

// fixAllEnabled enables Fix All Lint Problems while the document has a
// marker other than a syntax error. A marker without a fix still enables
// it; Monaco then says no fix is available. Off while the file is locked.
func (s *Shell) fixAllEnabled() bool {
	return s.controls.Edit && s.Editor != nil && s.Editor.LintMarkers() > 0
}

// paneTitle is a View menu title for pane: "Show Sidebar" while it is
// collapsed, "Hide Sidebar" while it shows.
func paneTitle(pane string, collapsed bool) string {
	if collapsed {
		return "Show " + pane
	}

	return "Hide " + pane
}
