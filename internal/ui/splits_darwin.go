//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// AppKit autosave names bqui used before the window frame and split sizes
// moved into its own layout (store.Layout); they are read once to migrate.
const (
	editorSplitAutosave = "BQUIEditorResults"
	mainSplitAutosave   = "BQUIMainSplit"
)

// Panes of the outer split view that can be collapsed.
const (
	sidebarItem   = 0
	contentItem   = 1 // the editor and results
	inspectorItem = 2
)

// restoreFrames puts the window and its dividers where the user left them,
// once the window is set up. It reports false when no split sizes were
// saved (first launch), so the defaults apply. A layout saved before
// version 2 reads them from AppKit's autosave instead, once. Either way
// the old autosave keys are removed.
func (s *Shell) restoreFrames() bool {
	if s.opts.Deterministic {
		return false
	}

	defer ResetSavedFrames(s.opts.AutosaveSuffix)

	if s.State.FromAutosave() && s.id == store.FirstWindow {
		return s.restoreFromAutosave()
	}

	frame, splits := s.layout.LaunchFrame()
	if frame != "" {
		objc.Msg(s.Window, "setFrameFromString:", objc.String(frame))
	}

	if splits == nil {
		return false
	}

	s.applySplits(*splits)

	return true
}

// restoreFromAutosave reads the frame and split sizes AppKit saved for the
// single window of earlier versions, and records them in the layout.
func (s *Shell) restoreFromAutosave() bool {
	suffix := s.opts.AutosaveSuffix

	if frame := appkit.DefaultString(appkit.WindowAutosaveKey(windowAutosaveID + suffix)); frame != "" {
		objc.Msg(s.Window, "setFrameFromString:", objc.String(frame))
	}

	objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

	outer := appkit.RestoreSplit(objc.Msg(s.Split, "splitView"), mainSplitAutosave+suffix)
	inner := appkit.RestoreSplit(objc.Msg(s.contentSplit, "splitView"), editorSplitAutosave+suffix)

	if folded := appkit.SplitAutosaveFolded(mainSplitAutosave + suffix); len(folded) > inspectorItem {
		s.setPaneCollapsed(sidebarItem, folded[sidebarItem])
		s.setPaneCollapsed(inspectorItem, folded[inspectorItem])
	}

	s.recordFrame()

	return outer && inner
}

// applySplits moves the dividers to splits and collapses the panes it
// says were collapsed.
func (s *Shell) applySplits(sp store.Splits) {
	objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

	inner := objc.Msg(s.contentSplit, "splitView")
	outer := objc.Msg(s.Split, "splitView")

	if sp.Editor > 0 {
		objc.Msg(inner, "setPosition:ofDividerAtIndex:", sp.Editor, int64(0))
	}

	if sp.Sidebar > 0 {
		objc.Msg(outer, "setPosition:ofDividerAtIndex:", sp.Sidebar, int64(0))
	}

	if sp.Inspector > 0 {
		w := objc.Send[appkit.Rect](outer, "bounds").Size.Width
		objc.Msg(outer, "setPosition:ofDividerAtIndex:", w-sp.Inspector, int64(1))
	}

	s.setPaneCollapsed(sidebarItem, sp.SidebarCollapsed)
	s.setPaneCollapsed(inspectorItem, sp.InspectorCollapsed)
	s.setPaneCollapsed(contentItem, sp.ContentCollapsed && !sp.InspectorCollapsed)
	s.splits = sp
}

func (s *Shell) paneCollapsed(i int) bool {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))

	return i < len(items) && objc.Send[bool](items[i], "isCollapsed")
}

// ToggleContent collapses the editor and results, giving the inspector
// the window's width, or shows them again (View menu). The inspector
// shows while they are collapsed.
func (s *Shell) ToggleContent() {
	collapse := !s.paneCollapsed(contentItem)
	if collapse {
		s.setPaneCollapsed(inspectorItem, false)
	}

	s.setPaneCollapsed(contentItem, collapse)
}

// showResultsTab shows the Results tab, and the editor and results when
// they are collapsed (the status bar's run segment).
func (s *Shell) showResultsTab() {
	s.setPaneCollapsed(contentItem, false)
	s.SelectTab(TabResults)
}

// keepContentShown shows the editor and results again when they are
// collapsed while the inspector is too, so the window is never left
// with the sidebar alone or nothing (the inspector was toggled off).
func (s *Shell) keepContentShown() {
	if s.paneCollapsed(contentItem) && s.paneCollapsed(inspectorItem) {
		s.setPaneCollapsed(contentItem, false)
	}
}

// watchContent runs keepContentShown after each change of the outer
// split, on the next turn of the main loop (not inside AppKit's layout).
// The observer lives as long as the window's split view.
func (s *Shell) watchContent() {
	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	sv := objc.Msg(s.Split, "splitView")
	queued := false
	check := func(objc.ID) {
		if queued {
			return
		}

		queued = true

		s.main(func() {
			queued = false
			s.keepContentShown()
			if s.lineage != nil { // a drag may have collapsed the results
				s.lineage.sync()
			}
			s.syncDocTablesVisible()
		})
	}

	objc.Msg(center, "addObserver:selector:name:object:", objc.TargetFor(sv, check), objc.Sel(objc.ActionSelector),
		objc.String("NSSplitViewDidResizeSubviewsNotification"), sv)
}

func (s *Shell) setPaneCollapsed(i int, collapsed bool) {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
	if i < len(items) && objc.Send[bool](items[i], "isCollapsed") != collapsed {
		objc.Msg(items[i], "setCollapsed:", collapsed)
	}

	if i == contentItem && s.lineage != nil {
		s.lineage.sync()
	}

	if i == sidebarItem {
		s.syncDocTablesVisible()
	}
}

// currentSplits reads the divider positions; a collapsed pane keeps the
// size it had before it collapsed, so expanding it after a relaunch
// restores that size.
func (s *Shell) currentSplits() store.Splits {
	sp := s.splits
	sp.SidebarCollapsed, sp.InspectorCollapsed = s.paneCollapsed(sidebarItem), s.paneCollapsed(inspectorItem)
	sp.ContentCollapsed = s.paneCollapsed(contentItem)

	outer := objc.ArrayItems(objc.Msg(objc.Msg(s.Split, "splitView"), "arrangedSubviews"))
	inner := objc.ArrayItems(objc.Msg(objc.Msg(s.contentSplit, "splitView"), "arrangedSubviews"))

	if !sp.SidebarCollapsed && len(outer) > sidebarItem {
		sp.Sidebar = appkit.ViewBounds(outer[sidebarItem]).Size.Width
	}

	if !sp.InspectorCollapsed && len(outer) > inspectorItem {
		sp.Inspector = appkit.ViewBounds(outer[inspectorItem]).Size.Width
	}

	if len(inner) > 0 {
		sp.Editor = appkit.ViewBounds(inner[0]).Size.Height
	}

	s.splits = sp

	return sp
}

// recordFrame saves the window frame and divider positions in the layout.
func (s *Shell) recordFrame() {
	if s.opts.Deterministic || s.Window == objc.Nil {
		return
	}

	s.layout.SetFrame(objc.GoString(objc.Msg(s.Window, "stringWithSavedFrame")), s.currentSplits())
}

// watchFrames records the frame and dividers whenever the window moves or
// resizes or a divider moves (the layout write is debounced). The
// observers live as long as the window and its split views.
func (s *Shell) watchFrames() {
	if s.opts.Deterministic {
		return
	}

	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	sel := objc.Sel(objc.ActionSelector)
	record := func(objc.ID) { s.recordFrame() }

	for _, n := range []string{"NSWindowDidMoveNotification", "NSWindowDidResizeNotification"} {
		objc.Msg(center, "addObserver:selector:name:object:", objc.TargetFor(s.Window, record), sel, objc.String(n), s.Window)
	}

	for _, sv := range []objc.ID{objc.Msg(s.Split, "splitView"), objc.Msg(s.contentSplit, "splitView")} {
		objc.Msg(center, "addObserver:selector:name:object:", objc.TargetFor(sv, record), sel,
			objc.String("NSSplitViewDidResizeSubviewsNotification"), sv)
	}
}

// applyDefaultSplits gives the editor ~55% of the content height, the
// sidebar room for names and the inspector room for a schema.
func (s *Shell) applyDefaultSplits() {
	objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

	inner := objc.Msg(s.contentSplit, "splitView")
	h := objc.Send[appkit.Rect](inner, "bounds").Size.Height
	objc.Msg(inner, "setPosition:ofDividerAtIndex:", h*editorShare, int64(0))

	// Divider 0 ends the sidebar; divider 1 separates the content from the
	// inspector.
	outer := objc.Msg(s.Split, "splitView")
	w := objc.Send[appkit.Rect](outer, "bounds").Size.Width
	objc.Msg(outer, "setPosition:ofDividerAtIndex:", s.defaultSidebarWidth(w), int64(0))
	objc.Msg(outer, "setPosition:ofDividerAtIndex:", w-inspectorWidth, int64(1))
}

// defaultSidebarWidth is the sidebar's width in a new layout and after
// Reset Interface for an outer split w points wide: sidebarWidth scaled
// with the interface font size, cut so the content keeps contentMin beside
// the default inspector, and never under the sidebar's minimum.
func (s *Shell) defaultSidebarWidth(w float64) float64 {
	div := objc.Send[float64](objc.Msg(s.Split, "splitView"), "dividerThickness")
	side := min(appkit.UISize(sidebarWidth), w-inspectorWidth-contentMin-2*div)

	if items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems")); len(items) > sidebarItem {
		side = max(side, objc.Send[float64](items[sidebarItem], "minimumThickness"))
	}

	return side
}

// ResetSavedFrames forgets the window frame and split sizes AppKit saved
// under the autosave suffix before bqui kept them in its layout
// (--reset-state, and every launch once they are migrated).
func ResetSavedFrames(suffix string) {
	appkit.RemoveDefault(appkit.WindowAutosaveKey(windowAutosaveID + suffix))
	appkit.RemoveDefault(appkit.SplitAutosaveKey(editorSplitAutosave + suffix))
	appkit.RemoveDefault(appkit.SplitAutosaveKey(mainSplitAutosave + suffix))
}

// AutosaveKeys are the user-defaults keys AppKit used for the window frame,
// the outer split and the editor/results split under suffix (smoke checks
// of the migration).
func AutosaveKeys(suffix string) (window, mainSplit, editorSplit string) {
	return appkit.WindowAutosaveKey(windowAutosaveID + suffix),
		appkit.SplitAutosaveKey(mainSplitAutosave + suffix),
		appkit.SplitAutosaveKey(editorSplitAutosave + suffix)
}

// ContentCollapsed reports whether the editor and results are collapsed
// (smoke checks).
func (s *Shell) ContentCollapsed() bool { return s.paneCollapsed(contentItem) }

// SidebarWidth is the sidebar's width, and collapsed reports whether the
// sidebar and the inspector are collapsed (smoke checks).
func (s *Shell) SidebarWidth() (width float64, sidebarCollapsed, inspectorCollapsed bool) {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
	outer := objc.ArrayItems(objc.Msg(objc.Msg(s.Split, "splitView"), "arrangedSubviews"))

	if len(outer) > sidebarItem {
		width = appkit.ViewBounds(outer[sidebarItem]).Size.Width
	}

	if len(items) > inspectorItem {
		sidebarCollapsed = objc.Send[bool](items[sidebarItem], "isCollapsed")
		inspectorCollapsed = objc.Send[bool](items[inspectorItem], "isCollapsed")
	}

	return width, sidebarCollapsed, inspectorCollapsed
}

// SplitPositions returns the editor height and the inspector width.
func (s *Shell) SplitPositions() (editorHeight, inspectorWidth float64) {
	inner := objc.ArrayItems(objc.Msg(objc.Msg(s.contentSplit, "splitView"), "arrangedSubviews"))
	outer := objc.ArrayItems(objc.Msg(objc.Msg(s.Split, "splitView"), "arrangedSubviews"))

	if len(inner) > 0 && len(outer) > 2 {
		editorHeight = appkit.ViewBounds(inner[0]).Size.Height
		inspectorWidth = appkit.ViewBounds(outer[2]).Size.Width
	}

	return editorHeight, inspectorWidth
}

// SetSplitPositions moves the editor/results and content/inspector
// dividers, as dragging them would.
func (s *Shell) SetSplitPositions(editorHeight, inspectorWidth float64) {
	objc.Msg(objc.Msg(s.contentSplit, "splitView"), "setPosition:ofDividerAtIndex:", editorHeight, int64(0))

	outer := objc.Msg(s.Split, "splitView")
	w := objc.Send[appkit.Rect](outer, "bounds").Size.Width
	objc.Msg(outer, "setPosition:ofDividerAtIndex:", w-inspectorWidth, int64(1))
}

// ForgetSavedFrames removes the window frame and split sizes saved under
// the shell's autosave suffix (smoke clean-up).
func (s *Shell) ForgetSavedFrames() { ResetSavedFrames(s.opts.AutosaveSuffix) }

// Layout is the window's part of the saved state (smoke checks).
func (s *Shell) Layout() app.Window { return s.layout }

// AutosaveSuffix is the suffix of the AppKit autosave names the window
// migrates from (smoke checks).
func (s *Shell) AutosaveSuffix() string { return s.opts.AutosaveSuffix }

// WindowID is the window's ID in the saved layout.
func (s *Shell) WindowID() string { return s.id }
