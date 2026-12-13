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

// Sidebar sections, shown one under the other in the unified sidebar.
const (
	SidebarExplorer = iota
	SidebarWorkbooks
)

// sidebar hosts the unified sidebar: the saved queries and the Explorer in one
// tree. The Explorer model is created before this runs.
func (s *Shell) sidebar() objc.ID {
	s.Workbooks = newWorkbooksPane(s)
	s.unified = newUnifiedSidebar(s)

	v := appkit.NewView()
	appkit.AddFilling(v, s.unified.View, 0)

	// The Explorer and Queries panes keep their outlines, hidden: the unified
	// sidebar shows their rows. Their views stay in the hierarchy so AppKit
	// keeps them alive.
	for _, pane := range []objc.ID{s.Explorer.View, s.Workbooks.View} {
		appkit.SetHidden(pane, true)
		objc.Msg(v, "addSubview:", pane)
	}

	s.unified.Refresh()

	return v
}

// fitSidebarMin keeps the sidebar at least as wide as its filter field and
// its rows need.
func (s *Shell) fitSidebarMin() {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
	if len(items) <= sidebarItem || s.unified == nil {
		return
	}

	need := math.Ceil(objc.Send[appkit.Size](s.unified.View, "fittingSize").Width)
	objc.Msg(items[sidebarItem], "setMinimumThickness:", max(sidebarMin, need))
}

// SidebarFit returns the sidebar's minimum width and the width its head needs
// (the Search field and star at their insets), which the minimum covers
// (smoke checks).
func (s *Shell) SidebarFit() (minWidth, need float64) {
	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))
	if len(items) > sidebarItem {
		minWidth = objc.Send[float64](items[sidebarItem], "minimumThickness")
	}

	return minWidth, math.Ceil(objc.Send[appkit.Size](s.unified.View, "fittingSize").Width)
}

// SelectSidebar opens section i (SidebarExplorer or SidebarWorkbooks) of the
// unified sidebar and records it.
func (s *Shell) SelectSidebar(i int) {
	if i == SidebarWorkbooks || (s.Workbooks != nil && !s.Workbooks.read && s.unified.sectionOpen("queries")) {
		s.Workbooks.Reload()
	}

	s.unified.ShowSection(i)
	s.recordSidebar(i)
	s.syncDocTablesVisible()
}

// restoreWorkspace puts the persisted tab into the editor.
func (s *Shell) restoreWorkspace() {
	s.showDocument()
	s.updateTitle()

	var (
		skipped *app.RestoreSkippedError
		changed *app.FileChangedError
	)

	switch err := s.Workspace.RestoreErr(); {
	case errors.As(err, &skipped), errors.As(err, &changed):
		s.warn(err.Error() + ".")
	case err != nil:
		s.fail("Could not reopen the query", err)
	}

	if on, id := s.Workspace.SessionMode(); on && id != "" {
		s.status("BigQuery session restored: " + id)
	}
}

// syncDocPath moves the editor's document under its current path after the
// open query or its workbook is renamed or moved, so bqpls resolves the new
// folder's .bqlang/config.toml.
func (s *Shell) syncDocPath() {
	if path := s.Workspace.DocPath(); path != s.docPath {
		if s.docPath != "" || path != "" {
			s.hadDocPath = true
		}

		s.docPath = path
		s.lastScratchURI = ""
		s.resetCostWatch()
		s.clearEditorRun()
		s.renderEditorNote()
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
	if s.Workspace.Autosaves() {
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

	return s.confirmFileChanges()
}

// confirmFileChanges asks Save / Cancel / Don't Save about unsaved
// edits in a file that only Save writes (Workspace.Autosaves is false),
// and reports whether the caller may go on: Save wrote the file, or
// the user chose Don't Save. Any other document goes on at once. The
// caller collects the editor's last reports first (leaveFile, the close
// and the quit), so the question and Save cover the text on screen.
//
// Don't Save leaves the edits in the tab, which still shows them: the
// switch replaces them only if it succeeds, and a close or quit the user
// cancels later keeps them. It is remembered for that text (declined),
// so the next question about the same edits, such as the quit after the
// last window's close, goes on without asking again.
func (s *Shell) confirmFileChanges() bool {
	if !s.Workspace.Unsaved() || s.Workspace.Autosaves() {
		return true
	}

	t := s.Workspace.Tab()
	edits := declinedEdits{doc: s.Workspace.DocKey(), text: t.SQL}

	if s.declined == edits {
		return true
	}

	switch s.ask("Save changes to “"+t.Title+"”?", "Your changes will be lost if you don't save them.", "Save", "Cancel", "Don't Save") {
	case appkit.AlertFirst:
		return s.SaveQuery()
	case appkit.AlertThird:
		s.declined = edits

		return true
	}

	return false
}

// declinedEdits are edits the user chose not to save: the document and
// its text then.
type declinedEdits struct {
	doc, text string
}

// ask shows a modal alert and returns the button chosen (appkit.Confirm).
// Tests answer through s.confirm; a deterministic run answers the third
// button (Don't Save), as keepChanges skips its question there.
func (s *Shell) ask(message, info string, buttons ...string) int {
	switch {
	case s.confirm != nil:
		return s.confirm(message, info, buttons...)
	case s.opts.Deterministic:
		return appkit.AlertThird
	}

	return appkit.Confirm(message, info, buttons...)
}

// asksBeforeLeaving reports whether replacing the open document must
// first collect the editor's last reports and maybe ask: it is a file
// that only Save writes, in a window with a library. A window without a
// library (tests, a library that failed to open) asks synchronously, as
// before (keepChanges), so its switches stay immediate.
func (s *Shell) asksBeforeLeaving() bool {
	return s.Workspace.Library() != nil && s.Workspace.Tab().File != "" && !s.Workspace.Autosaves()
}

// leaveFile runs proceed, which replaces the open document, once the
// open file's edits are settled. A library query (it saves itself) or
// unlinked text goes on at once. A file that only Save writes first
// collects the editor's last reports (keystrokes still in the page's
// debounce), then asks Save / Cancel / Don't Save on a later main-loop
// turn, so nothing typed before the switch is lost unasked. A newer
// leaveFile, or another document shown meanwhile, drops the older one.
// Inside proceed, a nested leaveFile goes on at once.
func (s *Shell) leaveFile(proceed func()) {
	if s.leaving || !s.asksBeforeLeaving() {
		proceed()

		return
	}

	s.leaveSeq++
	seq, key := s.leaveSeq, s.Workspace.DocKey()

	s.afterEditorReports(func() {
		s.main(func() {
			if seq != s.leaveSeq || s.Workspace.DocKey() != key || !s.confirmFileChanges() {
				return
			}

			// The question runs a modal loop, in which the window may
			// have closed (another alert, a quit).
			if s.closed || seq != s.leaveSeq {
				return
			}

			s.leaving = true
			defer func() { s.leaving = false }()

			proceed()
		})
	})
}

// ChooseQuery shows an open panel in the saved-queries folder.
func (s *Shell) ChooseQuery() {
	if path, ok := appkit.OpenFile("Open Query", s.Workspace.QueriesDir(), "sql"); ok {
		s.OpenQuery(path)
	}
}

// OpenQuery loads a .sql file into the editor.
func (s *Shell) OpenQuery(path string) {
	s.leaveFile(func() {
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
	})
}

// SaveQuery saves to the linked file, or asks for a file; false if the
// save did not happen.
func (s *Shell) SaveQuery() bool {
	// A draft has no file yet: Save creates its query.
	if _, ok := s.Workspace.Draft(); ok {
		return s.keepDraft("")
	}

	path := s.Workspace.Tab().File

	// The file changed on disk since these edits began: saving replaces
	// the newer text, so ask first.
	if s.Workspace.ChangedOnDisk() && s.ask("“"+filepath.Base(path)+"” changed on disk since these edits began.",
		"Saving replaces the newer text in the file with the editor's.", "Save Anyway", "Cancel") != appkit.AlertFirst {
		return false
	}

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

	s.Workbooks.rebuild()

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

	// Recording is asynchronous; refresh the Runs tab and the job tree's
	// past runs shortly after.
	if fileID != "" && fileID == s.Workspace.FileID() {
		time.AfterFunc(runsRefreshDelay, func() {
			s.main(func() {
				s.Runs.Reload()
				s.loadPastRuns()
			})
		})
	}
}

const runsRefreshDelay = 200 * time.Millisecond
