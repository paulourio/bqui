//go:build darwin

package ui

import (
	"errors"
	"slices"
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
	texts, indent, path := runTexts(er), er.indent, strings.Split(col.Name, ".")

	go func() {
		plans, err := planSortEdits(texts, indent, path, desc)

		s.main(func() { s.applySortEdit(er, plans, err, path, desc) })
	}()
}

// maxRunTexts bounds the texts of a run a sort edit may meet: the run's
// SQL and the results of its latest edits.
const maxRunTexts = 9

// runTexts are the texts of er's query a sort edit may meet, newest
// first: what its edits left (an undo goes back to an earlier one), then
// the SQL the run sent.
func runTexts(er *editorRun) []string {
	if len(er.texts) == 0 {
		return []string{er.sql}
	}

	out := slices.Clone(er.texts)
	slices.Reverse(out)

	return out
}

// noteRunText records a text an edit left, newest last: the run's SQL
// stays first, and the oldest edit results go past maxRunTexts.
func noteRunText(er *editorRun, text string) {
	if len(er.texts) == 0 {
		er.texts = []string{er.sql}
	}

	er.texts = slices.DeleteFunc(er.texts[1:], func(t string) bool { return t == text })
	er.texts = append([]string{er.sql}, er.texts...)

	if text != er.sql {
		er.texts = append(er.texts, text)
	}

	if len(er.texts) > maxRunTexts {
		er.texts = append(er.texts[:1], er.texts[len(er.texts)-maxRunTexts+1:]...)
	}
}

// sortPlan is a sort's edit planned on one text of the run.
type sortPlan struct {
	text  string
	edits []sqlorder.Edit
}

// planSortEdits plans the edit on each text (off the main thread); the
// error is the newest text's when none can be edited.
func planSortEdits(texts []string, indent string, path []string, desc bool) ([]sortPlan, error) {
	var (
		plans []sortPlan
		first error
	)

	for _, t := range texts {
		edits, err := sqlorder.PlanAt(t, indent, path, desc)
		if err != nil {
			if first == nil {
				first = err
			}

			continue
		}

		plans = append(plans, sortPlan{text: t, edits: edits})
	}

	if len(plans) == 0 {
		return nil, first
	}

	return plans, nil
}

// applySortEdit asks the editor to apply the plan whose text the document
// still holds, and records the text the edit leaves, so later sorts of the
// same result (and sorts after an undo) keep editing it.
func (s *Shell) applySortEdit(er *editorRun, plans []sortPlan, err error, path []string, desc bool) {
	if err != nil {
		reason := err.Error()
		if r, ok := errors.AsType[*sqlorder.RefusalError](err); ok {
			reason = r.Reason
		}

		s.status("Query not changed: " + reason)
		s.sortEditDone()

		return
	}

	pos := func(text string, off int) lsp.Position {
		l, c := app.ByteDocPos(text, er.origin, off)

		return lsp.Position{Line: l, Character: c}
	}

	cands := make([]editor.Candidate, len(plans))
	for i, pl := range plans {
		edits := make([]editor.TextEdit, len(pl.edits))
		for j, e := range pl.edits {
			edits[j] = editor.TextEdit{Range: lsp.Range{Start: pos(pl.text, e.Start), End: pos(pl.text, e.End)}, Text: e.Text}
		}

		cands[i] = editor.Candidate{
			Range: lsp.Range{Start: pos(pl.text, 0), End: pos(pl.text, len(pl.text))}, Text: pl.text, Edits: edits,
		}
	}

	s.Editor.ApplyEdits(er.doc, cands, func(a editor.EditsApplied) {
		defer s.sortEditDone()

		if !a.OK || a.Candidate < 0 || a.Candidate >= len(plans) {
			s.status("Query not changed: " + a.Reason)

			return
		}

		pl := plans[a.Candidate]
		noteRunText(er, sqlorder.Apply(pl.text, pl.edits))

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
