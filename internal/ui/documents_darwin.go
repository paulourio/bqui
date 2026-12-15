//go:build darwin

package ui

import (
	"path/filepath"
	"sync"

	"github.com/paulourio/bqui/internal/appkit"
)

// quitFlushTimeout bounds the wait for the editor's last reports when
// quitting (seconds).
const quitFlushTimeout = 1.5

// showDocument puts the workspace's current document in the editor, with
// its saved view state (cursor, scroll, folds) when there is one.
func (s *Shell) showDocument() {
	t := s.Workspace.Tab()
	key := s.Workspace.DocKey()

	view := s.layout.ViewState(key) // a draft's new key has none
	s.declined = declinedEdits{}

	prevRun := s.editorRun
	if s.docPath != "" {
		s.hadDocPath = true
	}

	s.docPath = s.Workspace.DocPath()
	s.lastScratchURI = ""
	if s.docPath != "" {
		s.hadDocPath = true
	}
	s.resetCostWatch()
	s.clearEditorRun()
	s.renderEditorNote()

	access := s.Workspace.Access()
	s.lockShown = access
	_, _, lockMsg := lockText(access, s.lockName())

	s.Editor.SetDocument(Document{
		Key: key, Text: t.SQL, View: view, Path: s.docPath,
		Line: t.CursorLine, Character: t.CursorCol,
		Locked: access.Locked, LockMessage: lockMsg,
	})
	s.renderLockNote(access)
	s.followDocument()
	s.reloadSnippets(false)
	s.followPanes(prevRun)
}

func (s *Shell) onEdited(c Change) {
	// Edits the user declined to save stay declined only while the text
	// is unchanged: any other text, even one later typed back, asks again.
	if c.Text != nil && c.Doc == s.declined.doc && *c.Text != s.declined.text {
		s.declined = declinedEdits{}
	}

	if lost := s.Workspace.EditedDoc(c.Doc, c.Text, c.Line, c.Character); lost != "" {
		s.warn("The last edits to " + filepath.Base(lost) + " were not saved: this file saves only with ⌘S.")
	}

	// The title only changes with the text (its edited marker). A draft's
	// first change of its text makes it a query.
	if c.Text != nil {
		s.keepEditedDraft()
		s.updateTitle()
	}
}

// onView keeps a document's view state, except a draft's: a draft that is
// dropped would leave its row behind (it is kept again after the draft
// becomes a query).
func (s *Shell) onView(doc, state string) {
	if d, ok := s.Workspace.Draft(); ok && d.ID == doc {
		return
	}

	s.layout.SetViewState(doc, state)
}

// PrepareQuit collects the editor's last reports (keystrokes and view
// state within the debounce), then calls reply. reply runs once, after
// the reports arrive or a timeout.
func (s *Shell) PrepareQuit(reply func()) {
	s.afterEditorReports(reply)
}

// afterEditorReports asks the editor for its pending reports and calls fn
// once, on the main thread, when they arrived or after quitFlushTimeout.
func (s *Shell) afterEditorReports(fn func()) {
	var once sync.Once

	done := func() { once.Do(fn) }

	s.Editor.Flush(done)
	appkit.After(quitFlushTimeout, done) // the guard: callers check closed (quit is app-wide)
}

// afterEditorReportsForSave asks the editor to optionally trim trailing
// whitespace and send its pending reports, then calls fn once on the main
// thread when they arrived or after quitFlushTimeout.
func (s *Shell) afterEditorReportsForSave(doc string, trim bool, fn func()) {
	var once sync.Once

	done := func() { once.Do(fn) }

	s.Editor.FlushForSave(doc, trim, done)
	appkit.After(quitFlushTimeout, done) // the guard: callers check closed (quit is app-wide)
}

// SaveNow saves the open query with the text the editor shows, including
// keystrokes still in the page's debounce (File ▸ Save, ⌘S). When
// [ui.editor] trim_trailing_whitespace is on and no confirmation or Save As
// dialog is needed, trailing spaces and tabs are trimmed in the editor
// before flushing. The save runs on the next main-loop turn, outside
// WebKit's message callback, because Save As runs a modal panel. It is
// skipped when another document opened meanwhile.
func (s *Shell) SaveNow() {
	key := s.Workspace.DocKey()
	_, isDraft := s.Workspace.Draft()
	trimNow := s.trimTrailing && !s.Workspace.Access().ReadOnly && !s.Workspace.ChangedOnDisk() && (s.Workspace.Tab().File != "" || isDraft)

	s.afterEditorReportsForSave(key, trimNow, func() {
		s.main(func() {
			if s.Workspace.DocKey() == key {
				s.SaveQuery()
			}
		})
	})
}

// SaveAsNow saves the open query to a new file with the text the editor
// shows, including keystrokes still in the page's debounce (File ▸ Save As…,
// ⇧⌘S). Trimming waits until a destination is chosen so Cancel leaves the
// editor untouched.
func (s *Shell) SaveAsNow() {
	key := s.Workspace.DocKey()

	s.afterEditorReports(func() {
		s.main(func() {
			if s.Workspace.DocKey() == key {
				s.SaveQueryAs()
			}
		})
	})
}
