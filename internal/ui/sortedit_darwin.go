//go:build darwin

package ui

import (
	"errors"
	"strings"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// A sort writes its order into the query in the editor, so the next run
// comes back sorted ([ui.results] sort_edits_query). The edit is planned
// on the SQL the run sent (sqlorder.Plan, off the main thread) and
// applied only while the document still holds that text, as one undo
// step. The result on screen is sorted either way.

// sortEdits is the Shell's state for these edits (main thread).
type sortEdits struct {
	mode string // app.SortEditsQuery
	busy bool   // an edit is being planned or applied
	next func() // the latest sort that waits for it
}

// editQueryForSort writes a ▲ or ▼ sort of col into the query that
// produced the shown result, when the setting asks for it and the result
// is the editor's run. Results that are not (a History job, a preview,
// Run Again) are left alone silently.
func (s *Shell) editQueryForSort(col results.Column, desc, onServer bool) {
	switch s.sortEdits.mode {
	case app.SortEditsNever:
		return
	case app.SortEditsJobs:
		if !onServer {
			return
		}
	}

	er, cur := s.editorRun, s.Results.Current()
	if er == nil || cur == nil || er.id != cur.Snapshot().ID || !er.placed || er.sql == "" {
		return
	}

	// Edit on the text the pending edit leaves, and only for this run: a
	// new run, or Server Order (cancelSortEdit), drops the waiting sort.
	if s.sortEdits.busy {
		s.sortEdits.next = func() {
			if s.editorRun == er {
				s.editQueryForSort(col, desc, onServer)
			}
		}

		return
	}

	if er.doc != s.Workspace.DocKey() {
		s.status("Query not changed: " + editor.ReasonOtherDoc)

		return
	}

	s.sortEdits.busy = true
	sql, indent, path := er.sql, er.indent, strings.Split(col.Name, ".")

	go func() {
		edits, err := sqlorder.PlanAt(sql, indent, path, desc)

		s.main(func() { s.applySortEdit(er, sql, edits, err, path, desc) })
	}()
}

// applySortEdit applies a planned edit to the editor and, once applied,
// makes the edited text the run's baseline, so later sorts of the same
// result keep editing it.
func (s *Shell) applySortEdit(er *editorRun, sql string, edits []sqlorder.Edit, err error, path []string, desc bool) {
	if err != nil {
		reason := err.Error()
		if r, ok := errors.AsType[*sqlorder.RefusalError](err); ok {
			reason = r.Reason
		}

		s.status("Query not changed: " + reason)
		s.sortEditDone()

		return
	}

	lsEdits := make([]editor.TextEdit, len(edits))
	for i, e := range edits {
		sl, sc := app.ByteDocPos(sql, er.origin, e.Start)
		el, ec := app.ByteDocPos(sql, er.origin, e.End)
		lsEdits[i] = editor.TextEdit{
			Range: lsp.Range{Start: lsp.Position{Line: sl, Character: sc}, End: lsp.Position{Line: el, Character: ec}},
			Text:  e.Text,
		}
	}

	s.Editor.ApplyEdits(er.doc, er.version, lsEdits, func(a editor.EditsApplied) {
		defer s.sortEditDone()

		if !a.OK {
			s.status("Query not changed: " + a.Reason)

			return
		}

		er.version, er.sql = a.Version, sqlorder.Apply(sql, edits)

		dir := ""
		if desc {
			dir = " DESC"
		}

		s.status("Added ORDER BY " + strings.Join(path, ".") + dir + " to the query")
	})
}

// cancelSortEdit drops a sort waiting to edit the query: the results went
// back to the server's order, which never edits it.
func (s *Shell) cancelSortEdit() { s.sortEdits.next = nil }

// sortEditDone ends an edit and starts the sort that waited for it.
func (s *Shell) sortEditDone() {
	s.sortEdits.busy = false

	if next := s.sortEdits.next; next != nil {
		s.sortEdits.next = nil
		next()
	}
}

// SetSortEditsMode overrides [ui.results] sort_edits_query until the next
// settings reload (smoke checks).
func (s *Shell) SetSortEditsMode(mode string) { s.sortEdits.mode = mode }

// lineIndent is the text before o on its line of doc when it is only
// blanks ("" otherwise): a run's first-line indentation.
func lineIndent(doc string, o app.RunOrigin) string {
	lines := strings.SplitN(doc, "\n", o.Line+2)
	if o.Line >= len(lines) || o.Character > len(lines[o.Line]) {
		return ""
	}

	// Blanks are one byte and one UTF-16 unit each.
	prefix := lines[o.Line][:o.Character]
	if strings.Trim(prefix, " \t") != "" {
		return ""
	}

	return prefix
}
