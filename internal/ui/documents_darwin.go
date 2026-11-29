//go:build darwin

package ui

import (
	"strings"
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
	var once sync.Once

	done := func() { once.Do(reply) }

	s.Editor.Flush(done)
	appkit.After(quitFlushTimeout, done)
}
