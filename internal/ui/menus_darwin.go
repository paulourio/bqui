//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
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
		{Title: "Zoom In", Symbol: "plus.magnifyingglass", ID: "bqui.zoomIn", Run: s.ZoomIn, Enabled: func() bool { return s.zoomEnabled(1) }},
		{Title: "Zoom Out", Symbol: "minus.magnifyingglass", ID: "bqui.zoomOut", Run: s.ZoomOut, Enabled: func() bool { return s.zoomEnabled(-1) }},
		{Title: "Actual Size", Symbol: "1.magnifyingglass", ID: "bqui.actualSize", Run: s.ActualSize, Enabled: func() bool { return s.zoomEnabled(0) }},
		{},
		{Title: "History", Symbol: "clock.arrow.circlepath", ID: "bqui.showHistory", Run: s.ShowHistory},
		{Title: "Refresh All Table Metadata", Symbol: "arrow.clockwise", ID: "bqui.refreshAllMetadata", Run: s.RefreshAllMetadata},
		{},
		s.themeMenu(),
		{},
		{Title: "Enter Full Screen", Symbol: "arrow.up.left.and.arrow.down.right", Action: "toggleFullScreen:", Key: "f", Mods: cmd | ctrl},
	}}
}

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
