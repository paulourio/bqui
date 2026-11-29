//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// referenceTarget picks the object Insert Reference and Copy SQL
// Reference act on: the explorer's selection while the explorer has focus,
// otherwise the inspector's object, otherwise the explorer's selection.
// ok filters the candidates. It reads cached state only (menu validation
// calls it on every pass).
func (s *Shell) referenceTarget(ok func(app.ObjectInfo) bool) (app.ObjectInfo, bool) {
	explorer, found := s.Explorer.Model.Info(s.Explorer.Outline.Selected())
	explorerOK := found && ok(explorer)

	if s.Explorer.Outline.Focused() {
		return explorer, explorerOK
	}

	if s.Inspector != nil && ok(s.Inspector.current) {
		return s.Inspector.current, true
	}

	return explorer, explorerOK
}

func canCopy(info app.ObjectInfo) bool { return info.CopyText() != "" }

// InsertReference inserts the selected object's SQL reference at the
// editor's cursor and focuses the editor (Edit ▸ Insert Reference).
func (s *Shell) InsertReference() {
	info, ok := s.referenceTarget(app.ObjectInfo.CanInsert)
	if !ok || s.readOnly {
		appkit.Beep()

		return
	}

	s.Editor.InsertText(info.SQLName())
	s.Editor.Focus()
}

func (s *Shell) insertEnabled() bool {
	_, ok := s.referenceTarget(app.ObjectInfo.CanInsert)

	return ok && !s.readOnly
}

// CopyReference copies the selected object's SQL reference (Edit ▸ Copy
// SQL Reference).
func (s *Shell) CopyReference() {
	info, ok := s.referenceTarget(canCopy)
	if !ok {
		appkit.Beep()

		return
	}

	appkit.CopyToPasteboard(info.CopyText())
}

func (s *Shell) copyEnabled() bool {
	_, ok := s.referenceTarget(canCopy)

	return ok
}

// copyText is what Edit ▸ Copy copies from the explorer tree.
func (p *ExplorerPane) copyText(id uint64) string {
	info, ok := p.Model.Info(id)
	if !ok {
		return ""
	}

	return info.CopyText()
}
