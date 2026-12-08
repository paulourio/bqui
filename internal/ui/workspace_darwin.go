//go:build darwin

package ui

import (
	"errors"
	"math"
	"path/filepath"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Sidebar sections.
const (
	SidebarExplorer = iota
	SidebarWorkbooks
)

// sidebar stacks the Explorer and Queries panes under a switcher.
func (s *Shell) sidebar() objc.ID {
	s.Workbooks = newWorkbooksPane(s)
	s.sideTabs = appkit.NewSegmented([]string{"Explorer", "Queries"}, s.SelectSidebar)
	s.sideViews = []objc.ID{s.Explorer.View, s.Workbooks.View}

	v := appkit.NewView()

	appkit.UseAutoLayout(s.sideTabs.View)
	objc.Msg(v, "addSubview:", s.sideTabs.View)

	content := appkit.NewView()
	appkit.UseAutoLayout(content)
	objc.Msg(v, "addSubview:", content)

	for _, sv := range s.sideViews {
		appkit.AddFilling(content, sv, 0)
	}

	// The switch starts at the Filter field's inset; a sidebar narrower
	// than the switch plus the inset slides it flush instead of cutting it.
	// The inset never sets the sidebar's width (sidebarSwitchInsetPrio).
	safeTop := objc.Msg(objc.Msg(v, "safeAreaLayoutGuide"), "topAnchor")
	inset := appkit.Equal(appkit.Anchor(s.sideTabs.View, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), sidebarInset)
	objc.Msg(inset, "setPriority:", sidebarSwitchInsetPrio)
	appkit.Activate(
		appkit.Equal(appkit.Anchor(s.sideTabs.View, "topAnchor"), safeTop, sidebarInset),
		inset,
		appkit.GreaterOrEqual(appkit.Anchor(s.sideTabs.View, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), 0),
		appkit.LessOrEqual(appkit.Anchor(s.sideTabs.View, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "topAnchor"), appkit.Anchor(s.sideTabs.View, "bottomAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "leadingAnchor"), appkit.Anchor(v, "leadingAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "trailingAnchor"), appkit.Anchor(v, "trailingAnchor"), 0),
		appkit.Equal(appkit.Anchor(content, "bottomAnchor"), appkit.Anchor(v, "bottomAnchor"), 0),
	)

	s.SelectSidebar(SidebarExplorer)

	return v
}

// sidebarSwitchInsetPrio is below every split item's holding priority
// (the content's is 250), so the switch's inset never widens a saved or
// dragged sidebar, nor holds the window wider than its minimum.
const sidebarSwitchInsetPrio = appkit.PriorityDefaultLow - 1

// fitSidebarMin keeps the sidebar at least as wide as its Explorer and
// Workbooks switch. The switch's segments grow with the interface font
// size; at large sizes a sidebar held at sidebarMin cut both titles. No
// inset is added: at the default size the switch is about 176 pt, and the
// window's 900 pt minimum leaves the sidebar little more than that beside
// the content's and the inspector's minimums, so at the minimum the switch
// gives up its leading inset instead.
func (s *Shell) fitSidebarMin() {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
	if len(items) <= sidebarItem || s.sideTabs == nil {
		return
	}

	s.sideTabs.ResetWidths()
	need := math.Ceil(objc.Send[appkit.Size](s.sideTabs.View, "fittingSize").Width)
	minW := max(sidebarMin, need)
	objc.Msg(items[sidebarItem], "setMinimumThickness:", minW)
}

// SidebarFit returns the sidebar's minimum width and the width of its
// Explorer and Workbooks switch (smoke checks).
func (s *Shell) SidebarFit() (minWidth, switchWidth float64) {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
	if len(items) > sidebarItem {
		minWidth = objc.Send[float64](items[sidebarItem], "minimumThickness")
	}

	return minWidth, appkit.ViewBounds(s.sideTabs.View).Size.Width
}

// SelectSidebar switches between Explorer and Workbooks.
func (s *Shell) SelectSidebar(i int) {
	s.sideTabs.Select(i)

	for j, sv := range s.sideViews {
		appkit.SetHidden(sv, j != i)
	}

	s.recordSidebar(i)
	s.syncDocTablesVisible()

	if i == SidebarWorkbooks {
		s.Workbooks.Reload()
	}
}

// restoreWorkspace puts the persisted tab into the editor.
func (s *Shell) restoreWorkspace() {
	s.showDocument()
	s.updateTitle()

	if on, id := s.Workspace.SessionMode(); on && id != "" {
		s.status("BigQuery session restored: " + id)
	}
}

// syncDocPath moves the editor's document under its current path after the
// open query or its workbook is renamed or moved, so bqpls resolves the new
// folder's .bqlang/config.toml.
func (s *Shell) syncDocPath() {
	if path := s.Workspace.DocPath(); path != s.docPath {
		s.docPath = path
		s.resetCostWatch()
		s.clearEditorRun()
		s.Editor.SetPath(path)
		s.followDocument()
		s.reloadSnippets(false)
	}
}

// updateTitle syncs the window with the open document: the note for a
// draft it replaced, the editor's path, the title and the sidebar
// selection.
func (s *Shell) updateTitle() {
	s.noteDroppedDraft()
	s.syncDocPath()
	s.showTitle()

	if s.Workbooks != nil {
		s.Workbooks.selectCurrent()
	}

	s.syncControls()
}

// showTitle sets the window's title (the query), subtitle (its folder, prefixed
// with the root folder name when windows span more than one root), titlebar
// proxy icon (representedURL), and edited dot from the open document; cheap
// enough to call after every autosave.
func (s *Shell) showTitle() {
	d := s.Workspace.DocTitle()
	lib := s.Workspace.Library()

	subtitle := d.Subtitle
	if s.App != nil && lib != nil && lib.Name != "" && s.distinctLibraryCount() > 1 {
		if subtitle == "" {
			subtitle = lib.Name
		} else {
			subtitle = lib.Name + " · " + subtitle
		}
	}

	repPath := ""
	if !d.Draft {
		if f := s.Workspace.Tab().File; f != "" {
			repPath = f
		} else if lib != nil && lib.Root != "" {
			repPath = lib.Root
		}
	}

	appkit.SetWindowRepresentedPath(s.Window, repPath)
	appkit.SetWindowDocument(s.Window, d.Title, subtitle, d.Edited, d.Draft)
}

// keepChanges asks before replacing edited text; false cancels.
func (s *Shell) keepChanges() bool {
	if !s.Workspace.Dirty() || s.opts.Deterministic {
		return true
	}

	t := s.Workspace.Tab()

	// Library queries autosave: switching away just saves.
	if _, ok := s.Workspace.CurrentQuery(); ok {
		return s.saved(t.File, s.Workspace.Save())
	}

	if t.File == "" {
		switch appkit.Confirm("Save this query before replacing it?",
			"The editor text is not saved to a file. It stays in run history only if it was run.",
			"Save As…", "Cancel", "Discard") {
		case appkit.AlertFirst:
			return s.SaveQueryAs()
		case appkit.AlertThird:
			return true
		}

		return false
	}

	switch appkit.Confirm("Save changes to “"+t.Title+"”?", "Your changes will be lost if you don't save them.", "Save", "Cancel", "Don't Save") {
	case appkit.AlertFirst:
		return s.SaveQuery()
	case appkit.AlertThird:
		return true
	}

	return false
}

// ChooseQuery shows an open panel in the saved-queries folder.
func (s *Shell) ChooseQuery() {
	if path, ok := appkit.OpenFile("Open Query", s.Workspace.QueriesDir(), "sql"); ok {
		s.OpenQuery(path)
	}
}

// OpenQuery loads a .sql file into the editor.
func (s *Shell) OpenQuery(path string) {
	if !s.keepChanges() {
		return
	}

	if _, err := s.Workspace.Open(path); err != nil {
		s.fail("", err)

		return
	}

	s.showDocument()
	s.updateTitle()
	s.status("Opened " + filepath.Base(path) + ".")
	s.Editor.Focus()
}

// SaveQuery saves to the linked file, or asks for a file; false if the
// save did not happen.
func (s *Shell) SaveQuery() bool {
	// A draft has no file yet: Save creates its query.
	if _, ok := s.Workspace.Draft(); ok {
		return s.keepDraft("")
	}

	path := s.Workspace.Tab().File

	err := s.Workspace.Save()
	if errors.Is(err, app.ErrNoFile) {
		return s.SaveQueryAs()
	}

	if !s.saved(path, err) {
		return false
	}

	switch serr := s.Workspace.SnapshotSaved(); {
	case errors.Is(serr, store.ErrSnapshotTooLarge):
		s.warn("Saved " + filepath.Base(s.Workspace.Tab().File) + ". No snapshot kept: the query is over 1 MiB.")
	case errors.Is(serr, app.ErrSnapshotBacklog):
		s.warn("Saved " + filepath.Base(s.Workspace.Tab().File) + ". No snapshot kept: earlier snapshots are still being written.")
	}

	return true
}

// SaveQueryAs asks for a file name in the saved-queries folder. A draft
// becomes its query in its workbook instead (see SaveQuery).
func (s *Shell) SaveQueryAs() bool {
	if _, ok := s.Workspace.Draft(); ok {
		return s.keepDraft("")
	}

	name := store.QueryFileName(s.Workspace.Tab().Title)
	if s.Workspace.Tab().File == "" {
		name = "query.sql"
	}

	path, ok := appkit.SaveFileIn("Save Query", s.Workspace.QueriesDir(), name)
	if !ok {
		return false
	}

	return s.SaveQueryTo(path)
}

// SaveQueryTo saves and links the editor text to path (smoke checks call
// this directly; menus go through the save panel). A path in the library
// adds a query there, which the other windows on it then list too.
func (s *Shell) SaveQueryTo(path string) bool {
	if !s.saved(path, s.Workspace.SaveAs(path, "", s.BillingProject())) {
		return false
	}

	if lib := s.Workspace.Library(); lib != nil {
		if _, ok := lib.Find(path); ok {
			s.libraryEdited(nil)
		}
	}

	return true
}

// saved reports a save of path: the error, or the title and the file it
// wrote.
func (s *Shell) saved(path string, err error) bool {
	if err != nil {
		s.fail("Save failed", err)

		return false
	}

	s.updateTitle()
	s.status("Saved " + filepath.Base(path) + ".")

	if s.sideTabs.Selected() == SidebarWorkbooks {
		s.Workbooks.rebuild()
	}

	return true
}

// ToggleSessionMode turns BigQuery session mode on or off for the tab.
func (s *Shell) ToggleSessionMode() {
	on, _ := s.Workspace.SessionMode()
	if on {
		s.EndSession()

		return
	}

	s.Workspace.SetSessionMode(true)
	s.status("Session mode on: the next run starts a BigQuery session; temp tables and variables persist between runs.")
}

// EndSession aborts the BigQuery session (if any) and leaves session mode.
func (s *Shell) EndSession() {
	_, id := s.Workspace.SessionMode()
	s.Workspace.SetSessionMode(false)

	if id == "" {
		s.status("Session mode off.")

		return
	}

	req := bq.QueryRequest{SQL: app.EndSessionSQL, Project: s.BillingProject(), SessionID: id}
	_ = s.applyConfig(&req) // labels; a configuration error must not keep the session open

	s.showRun(s.Runner.Start(req))
	s.status("Ending BigQuery session " + id + "…")
}

// sessionOn reports session mode (menu check mark).
func (s *Shell) sessionOn() bool {
	on, _ := s.Workspace.SessionMode()

	return on
}

// maxRecordedRuns bounds Shell.recorded: run IDs increase monotonically and
// at most MaxParkedRuns finished runs stay live, so older IDs are never seen
// again.
const maxRecordedRuns = 512

// markRecorded records id once and returns true the first time id is seen,
// pruning entries older than maxRecordedRuns behind id.
func (s *Shell) markRecorded(id int) bool {
	if s.recorded[id] {
		return false
	}

	if s.recorded == nil {
		s.recorded = map[int]bool{}
	}

	s.recorded[id] = true

	if len(s.recorded) > maxRecordedRuns {
		cutoff := id - maxRecordedRuns
		for k := range s.recorded {
			if k <= cutoff {
				delete(s.recorded, k)
			}
		}

		for len(s.recorded) > maxRecordedRuns {
			oldest := id
			for k := range s.recorded {
				if k < oldest {
					oldest = k
				}
			}

			delete(s.recorded, oldest)
		}
	}

	return true
}

// recordFinished stores a finished run once (session ID, history, and the
// query file it ran from).
func (s *Shell) recordFinished(snap app.RunSnapshot) {
	// Keyed by ID: a *Run key would keep every finished run, with its
	// grid and rows, alive for the whole session.
	// A Load Rows run continues a run recorded already.
	if !s.markRecorded(snap.ID) || snap.LoadsRows {
		return
	}

	// Forget the file before the end-session early return: every run
	// started from a file has an entry.
	fileID := s.runFiles[snap.ID]
	delete(s.runFiles, snap.ID)
	s.queryFinished(snap)
	s.Workspace.SnapshotRun(snap)

	if snap.SQL == app.EndSessionSQL {
		return
	}

	recorded := s.usage != nil && s.usage.Record(snap)
	if s.userUsage != nil && s.userUsage.RecordLocal(snap) {
		recorded = true
	}

	if recorded {
		s.refreshAllUsage()
	}

	s.Workspace.Finished(snap, s.BillingProject(), fileID)

	// Recording is asynchronous; refresh the Runs tab shortly after.
	if fileID != "" && fileID == s.Workspace.FileID() {
		time.AfterFunc(runsRefreshDelay, func() { s.main(s.Runs.Reload) })
	}
}

const runsRefreshDelay = 200 * time.Millisecond
