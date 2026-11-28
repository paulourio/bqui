//go:build darwin

package ui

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
