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
			{Title: "Workbooks", Symbol: "books.vertical", ID: "bqui.showWorkbooks", Run: func() { s.ShowSidebarTab(SidebarWorkbooks) }},
		}}},
		{Title: "Bottom Pane", Symbol: "rectangle.bottomhalf.inset.filled", Submenu: &appkit.Menu{Title: "Bottom Pane", Items: []appkit.MenuItem{
			s.bottomTabItem("Results", "tablecells", "bqui.showResults", TabResults),
			s.bottomTabItem("JSON", "curlybraces", "bqui.showJSON", TabJSON),
			s.bottomTabItem("Chart", "chart.bar", "bqui.showChart", TabChart),
			s.bottomTabItem("Execution Details", "list.bullet.indent", "bqui.showExecutionDetails", TabPlan),
			s.bottomTabItem("Execution Graph", "point.3.connected.trianglepath.dotted", "bqui.showExecutionGraph", TabGraph),
			s.bottomTabItem("Job Info", "info.circle", "bqui.showJobInfo", TabJob),
			s.bottomTabItem("History", "clock.arrow.circlepath", "bqui.showHistory", TabHistory),
		}}},
		{Title: "Inspector", Symbol: "sidebar.right", Submenu: &appkit.Menu{Title: "Inspector", Items: []appkit.MenuItem{
			s.inspectorTabItem("Schema", "list.bullet.rectangle", "bqui.inspectorSchema", segSchema),
			s.inspectorTabItem("Details", "info.circle", "bqui.inspectorDetails", segDetails),
			s.inspectorTabItem("Preview", "eye", "bqui.inspectorPreview", segPreview),
		}}},
		{},
		{Title: "Zoom In", Symbol: "plus.magnifyingglass", ID: "bqui.zoomIn", Run: s.ZoomIn, Enabled: func() bool { return s.zoomEnabled(1) }},
		{Title: "Zoom Out", Symbol: "minus.magnifyingglass", ID: "bqui.zoomOut", Run: s.ZoomOut, Enabled: func() bool { return s.zoomEnabled(-1) }},
		{Title: "Actual Size", Symbol: "1.magnifyingglass", ID: "bqui.actualSize", Run: s.ActualSize, Enabled: func() bool { return s.zoomEnabled(0) }},
		{},
		{Title: "Refresh All Table Metadata", Symbol: "arrow.clockwise", ID: "bqui.refreshAllMetadata", Run: s.RefreshAllMetadata},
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

// SidebarTab is the sidebar's tab, SidebarExplorer or SidebarWorkbooks
// (smoke checks).
func (s *Shell) SidebarTab() int { return s.sideTabs.Selected() }

// bottomTabItem is the View ▸ Bottom Pane item of tab i.
func (s *Shell) bottomTabItem(title, symbol, id string, i int) appkit.MenuItem {
	return appkit.MenuItem{
		Title: title, Symbol: symbol, ID: id,
		Run:     func() { s.ShowBottomTab(i) },
		Enabled: func() bool { return s.tabEnabled(i) },
	}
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

// inspectorTabItem is the View ▸ Inspector item of tab i.
func (s *Shell) inspectorTabItem(title, symbol, id string, i int) appkit.MenuItem {
	return appkit.MenuItem{
		Title: title, Symbol: symbol, ID: id,
		Run:     func() { s.ShowInspectorTab(i) },
		Enabled: func() bool { return s.Inspector.TabEnabled(i) },
	}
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

// queryInCurrentEnabled enables a table's Query in Current Query: it
// appends to the document, which a job's read-only SQL must not take.
func (s *Shell) queryInCurrentEnabled() bool { return !s.readOnly }

// fixAllEnabled enables Fix All Lint Problems while the document has a
// marker other than a syntax error and can be edited. A marker without
// a fix still enables it; Monaco then says no fix is available.
func (s *Shell) fixAllEnabled() bool {
	return !s.readOnly && s.Editor != nil && s.Editor.LintMarkers() > 0
}

// paneTitle is a View menu title for pane: "Show Sidebar" while it is
// collapsed, "Hide Sidebar" while it shows.
func paneTitle(pane string, collapsed bool) string {
	if collapsed {
		return "Show " + pane
	}

	return "Hide " + pane
}
