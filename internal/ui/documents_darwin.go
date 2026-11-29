//go:build darwin

package ui

import (
	"strings"
	"sync"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// quitFlushTimeout bounds the wait for the editor's last reports when
// quitting (seconds).
const quitFlushTimeout = 1.5

// showDocument puts the workspace's current document in the editor, with
// its saved view state (cursor, scroll, folds) when there is one.
func (s *Shell) showDocument() {
	t := s.Workspace.Tab()
	key := s.Workspace.DocKey()

	var view string
	if !strings.HasPrefix(key, "job:") {
		view = s.State.ViewState(key)
	}

	s.docPath = s.Workspace.DocPath()
	s.clearEditorRun()
	s.Editor.SetDocument(Document{
		Key: key, Text: t.SQL, View: view, Path: s.docPath,
		Line: t.CursorLine, Character: t.CursorCol,
	})
	s.followDocument()
	s.reloadSnippets(false)
}

func (s *Shell) onEdited(c Change) {
	s.Workspace.EditedDoc(c.Doc, c.Text, c.Line, c.Character)

	// The title only changes with the text (its edited marker).
	if c.Text != nil {
		s.updateTitle()
	}
}

func (s *Shell) onView(doc, state string) {
	if !strings.HasPrefix(doc, "job:") {
		s.State.SetViewState(doc, state)
	}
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
	appkit.After(quitFlushTimeout, done)
}

// SaveNow saves the open query with the text the editor shows, including
// keystrokes still in the page's debounce (File ▸ Save, ⌘S). The save runs
// on the next main-loop turn, outside WebKit's message callback, because
// Save As runs a modal panel. It is skipped when another document opened
// meanwhile.
func (s *Shell) SaveNow() {
	key := s.Workspace.DocKey()

	s.afterEditorReports(func() {
		objc.Main(func() {
			if s.Workspace.DocKey() == key {
				s.SaveQuery()
			}
		})
	})
}
