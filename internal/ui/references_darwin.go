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
func (s *Shell) unifiedReferenceTarget() (info app.ObjectInfo, found, treeFocus bool) {
	if s.unified == nil {
		return app.ObjectInfo{}, false, false
	}

	n, has := s.unified.nodes[s.unified.Outline.Selected()]
	if !has || n.header {
		return app.ObjectInfo{}, false, false
	}

	switch n.kind.Source {
	case app.SourceExplorer:
		if id, isNode := explorerNode(n); isNode {
			info, found = s.Explorer.Model.Info(id)
		}

		treeFocus = s.unified.Outline.Focused()
	case app.SourceCurrentQuery:
		if tid, isTable := s.unified.tableID(n); isTable {
			info, found = s.currentQueryObject(tid)
		}

		treeFocus = s.unified.Outline.Focused()
	case app.SourceQueries:
	}

	return info, found, treeFocus
}

func (s *Shell) currentQueryObject(tid uint64) (app.ObjectInfo, bool) {
	tn, ok := s.Workbooks.tables.byID[tid]
	if !ok || tn.Temp != nil || tn.Kind == app.KindPlaceholder || tn.Object.Kind == app.KindPlaceholder {
		return app.ObjectInfo{}, false
	}

	return tn.Object, true
}

func (s *Shell) referenceTarget(ok func(app.ObjectInfo) bool) (app.ObjectInfo, bool) {
	if uInfo, uFound, treeFocus := s.unifiedReferenceTarget(); treeFocus {
		return uInfo, uFound && ok(uInfo)
	} else if uFound && ok(uInfo) {
		if s.Inspector != nil && ok(s.Inspector.current) {
			return s.Inspector.current, true
		}

		return uInfo, true
	}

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

// telescopeKey returns the Telescope whose panel is the key window, this
// window's or another's: Insert Reference then acts on its selection, in
// its own window's editor. The menu that runs it may belong to another
// window, the one that was main last.
func (s *Shell) telescopeKey() (*pickerWindow, bool) {
	if w := s.searchWin; w != nil && w.isKey() {
		return w, true
	}

	if s.App == nil {
		return nil, false
	}

	for _, o := range s.windows {
		if w := o.searchWin; w != nil && w.isKey() {
			return w, true
		}
	}

	return nil, false
}

// InsertReference inserts the selected object's SQL reference at the
// editor's cursor and focuses the editor (Edit ▸ Insert Reference). While
// Telescope is key, it inserts Telescope's selection instead, and says
// why when the open file is locked (⌘I is Telescope's only insert). It
// beeps while the open file is locked otherwise.
func (s *Shell) InsertReference() {
	if w, ok := s.telescopeKey(); ok {
		w.insertReference()

		return
	}

	if !s.controls.Edit {
		appkit.Beep()

		return
	}

	info, ok := s.referenceTarget(app.ObjectInfo.CanInsert)
	if !ok {
		appkit.Beep()

		return
	}

	s.Editor.InsertText(info.SQLName())
	s.Editor.Focus()
}

// insertEnabled enables Insert Reference: while Telescope is key, for an
// insertable selection, even on a locked file (Telescope then says why it
// does not insert); otherwise for a target, while the file is not locked.
func (s *Shell) insertEnabled() bool {
	if w, ok := s.telescopeKey(); ok {
		_, ok = w.reference()

		return ok
	}

	if !s.controls.Edit {
		return false
	}

	_, ok := s.referenceTarget(app.ObjectInfo.CanInsert)

	return ok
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
