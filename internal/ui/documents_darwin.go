//go:build darwin

package ui

import (
	"sync"

	"github.com/paulourio/bqui/internal/appkit"
)

// quitFlushTimeout bounds the wait for the editor's last reports when
// quitting (seconds).
const quitFlushTimeout = 1.5

// showDocument puts the workspace's current document in the editor.
func (s *Shell) showDocument() {
	t := s.Workspace.Tab()
	s.Editor.SetDocument(Document{Key: s.Workspace.DocKey(), Text: t.SQL, Line: t.CursorLine, Character: t.CursorCol})
}

func (s *Shell) onEdited(c Change) {
	s.Workspace.EditedDoc(c.Doc, c.Text, c.Line, c.Character)

	// The title only changes with the text (its edited marker).
	if c.Text != nil {
		s.updateTitle()
	}
}

// PrepareQuit collects the editor's last reports (keystrokes within the
// debounce), then calls reply. reply runs once, after the reports arrive
// or a timeout.
func (s *Shell) PrepareQuit(reply func()) {
	var once sync.Once

	done := func() { once.Do(reply) }

	s.Editor.Flush(done)
	appkit.After(quitFlushTimeout, done)
}
