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
	mode    string // app.SortEditsQuery
	busy    bool   // an edit is being planned or applied
	next    func() // the latest sort that waits for it
	bindID  int    // restored/past run awaiting its job SQL to bind editorRun
	bindDoc string // document key bindID belongs to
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
	if er == nil || cur == nil || !er.placed || er.sql == "" {
		return
	}

	// The rows of a table a CTAS created: its ORDER BY would not order
	// the stored table.
	if sum := cur.Snapshot().Summary; sum != nil && app.ShowsCreatedRows(sum.Statement) && s.editsRun(er, cur) {
		s.status("Query not changed: " + app.ReasonCreatedTable)

		return
	}

	// A picked statement of the editor's script run edits that statement.
	var stmt *app.Statement

	if !er.ownsRun(cur.Snapshot().ID) {
		st, reason, ok := s.pick.sortTarget(er.id, cur)
		if !ok {
			return
		}

		if reason != "" {
			s.status("Query not changed: " + reason)

			return
		}

		stmt = &st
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

	spans := sortSpans(er, stmt)
	if len(spans) == 0 {
		s.status("Query not changed: " + app.ReasonStatementMoved)

		return
	}

	if er.doc != s.Workspace.DocKey() {
		s.status("Query not changed: " + editor.ReasonOtherDoc)

		return
	}

	s.sortEdits.busy = true
	path := strings.Split(col.Name, ".")
	ordinal := columnOrdinal(col)

	dir := ""
	if desc {
		dir = " DESC"
	}

	msg := "Added ORDER BY " + strings.Join(path, ".") + dir + " to the query"

	go func() {
		plans, err := planSortEdits(spans, path, ordinal, desc)

		s.main(func() { s.applyQueryEdits(er, plans, err, msg) })
	}()
}

// columnOrdinal returns col's 1-based top-level output position, or 0 for a
// struct leaf or a column without a field path.
func columnOrdinal(col results.Column) int {
	if len(col.Path) == 1 {
		return col.Path[0] + 1
	}

	return 0
}

// editQueryForExtend rewrites the editor query to append |> EXTEND and |> ORDER BY
// for a newly added derived column.
func (s *Shell) editQueryForExtend(spec sqlorder.ExtendSpec) {
	er, cur := s.editorRun, s.Results.Current()
	if er == nil || cur == nil || !er.placed || er.sql == "" {
		return
	}

	var stmt *app.Statement

	if !er.ownsRun(cur.Snapshot().ID) {
		st, reason, ok := s.pick.sortTarget(er.id, cur)
		if !ok {
			return
		}

		if reason != "" {
			s.status("Query not changed: " + reason)

			return
		}

		stmt = &st
	}

	if s.sortEdits.busy {
		s.sortEdits.next = func() {
			if s.editorRun == er {
				s.editQueryForExtend(spec)
			}
		}

		return
	}

	spans := sortSpans(er, stmt)
	if len(spans) == 0 {
		s.status("Query not changed: " + app.ReasonStatementMoved)

		return
	}

	if er.doc != s.Workspace.DocKey() {
		s.status("Query not changed: " + editor.ReasonOtherDoc)

		return
	}

	s.sortEdits.busy = true
	msg := "Added " + spec.Alias + " to the query"

	go func() {
		plans, err := planQueryEdits(spans, func(t, indent string) ([]sqlorder.Edit, error) {
			return sqlorder.PlanExtendAt(t, indent, spec)
		})

		s.main(func() { s.applyQueryEdits(er, plans, err, msg) })
	}()
}

// inferOrderByForResults returns the newest edited query text for ORDER BY
// inference when the shown result belongs to the active editor run.
func (s *Shell) inferOrderByForResults() string {
	er, cur := s.editorRun, s.Results.Current()
	if er != nil && cur != nil && er.ownsRun(cur.Snapshot().ID) {
		return runTexts(er)[0]
	}

	return ""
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
// stays first, and the oldest edit results go past maxRunTexts. from and
// edits made it: its steps (a script's statements are found through
// them) extend from's, while they stay under app.MaxEditSteps.
func noteRunText(er *editorRun, text, from string, edits []sqlorder.Edit) {
	if prev, ok := er.steps[from]; ok || from == er.sql {
		if steps, ok := prev.Then(edits); ok && text != er.sql {
			if er.steps == nil {
				er.steps = map[string]app.EditSteps{}
			}

			er.steps[text] = steps
		}
	}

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

	for t := range er.steps {
		if !slices.Contains(er.texts, t) {
			delete(er.steps, t)
		}
	}
}

// editsRun reports cur being er's run or a statement picked in it.
func (s *Shell) editsRun(er *editorRun, cur *app.Run) bool {
	_, _, ok := s.pick.sortTarget(er.id, cur)

	return ok || er.ownsRun(cur.Snapshot().ID)
}

// sortSpans are where a sort edit may go in er's texts, newest first:
// each whole text, or statement st's span in the texts it can be found
// in (nil st: the whole run).
func sortSpans(er *editorRun, st *app.Statement) []textSpan {
	texts := runTexts(er)
	spans := make([]textSpan, 0, len(texts))

	for _, t := range texts {
		if st == nil {
			spans = append(spans, textSpan{text: t, end: len(t), indent: er.indent})

			continue
		}

		steps, ok := er.steps[t]
		if start, end, found := app.StatementSpan(er.sql, steps, t, *st); found && (ok || t == er.sql) {
			spans = append(spans, textSpan{text: t, start: start, end: end, indent: spanIndent(t, start, er.indent)})
		}
	}

	return spans
}

// textSpan is where a sort edit goes in one text of the run: the whole
// text, or a picked statement's span, with the blanks before its first
// line.
type textSpan struct {
	text       string
	start, end int
	indent     string
}

// spanIndent is the indentation of a span starting at start in text:
// the blanks before it on its line (after the run's own indent on the
// first line), "" when other text precedes it.
func spanIndent(text string, start int, runIndent string) string {
	ls := strings.LastIndexByte(text[:start], '\n') + 1
	prefix := text[ls:start]

	if ls == 0 {
		prefix = runIndent + prefix
	}

	if strings.Trim(prefix, " \t") != "" {
		return ""
	}

	return prefix
}

// sortPlan is a sort's edit planned on one text of the run.
type sortPlan struct {
	text  string
	edits []sqlorder.Edit
}

// planSortEdits plans an ORDER BY edit on each text's span (off the main
// thread), in the whole text's offsets; the error is the newest text's
// when none can be edited. ordinal is the clicked column's 1-based
// top-level position (0 when unknown or a struct leaf).
func planSortEdits(spans []textSpan, path []string, ordinal int, desc bool) ([]sortPlan, error) {
	return planQueryEdits(spans, func(t, indent string) ([]sqlorder.Edit, error) {
		return sqlorder.PlanAtOrdinal(t, indent, path, ordinal, desc)
	})
}

// planQueryEdits plans an edit on each text's span (off the main thread), in
// the whole text's offsets; the error is the newest text's when none can be edited.
func planQueryEdits(spans []textSpan, planFn func(text, indent string) ([]sqlorder.Edit, error)) ([]sortPlan, error) {
	var (
		plans []sortPlan
		first error
	)

	for _, sp := range spans {
		edits, err := planFn(sp.text[sp.start:sp.end], sp.indent)
		if err != nil {
			if first == nil {
				first = err
			}

			continue
		}

		for i := range edits {
			edits[i].Start += sp.start
			edits[i].End += sp.start
		}

		plans = append(plans, sortPlan{text: sp.text, edits: edits})
	}

	if len(plans) == 0 {
		return nil, first
	}

	return plans, nil
}

// applyQueryEdits asks the editor to apply the plan whose text the document
// still holds, and records the text the edit leaves, so later edits of the
// same result (and edits after an undo) keep editing it.
func (s *Shell) applyQueryEdits(er *editorRun, plans []sortPlan, err error, successMsg string) {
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
		noteRunText(er, sqlorder.Apply(pl.text, pl.edits), pl.text, pl.edits)
		s.status(successMsg)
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

// bindRestoredRun watches a reopened or past run that belongs to the open
// query file so that, once its job SQL arrives and matches the open
// document, sorting its results can edit the query just like a fresh run.
func (s *Shell) bindRestoredRun(run *app.Run) {
	if run == nil {
		return
	}

	snap := run.Snapshot()
	s.sortEdits.bindID = snap.ID
	s.sortEdits.bindDoc = s.Workspace.DocKey()
	s.tryBindRestoredRun(snap)
}

// tryBindRestoredRun binds editorRun for a watched restored/past run once
// its job SQL is available and occurs uniquely in the open document.
func (s *Shell) tryBindRestoredRun(snap app.RunSnapshot) {
	if s.sortEdits.bindID == 0 || s.sortEdits.bindID != snap.ID || s.editorRun != nil {
		return
	}

	docKey := s.Workspace.DocKey()
	if s.sortEdits.bindDoc != docKey {
		s.sortEdits.bindID, s.sortEdits.bindDoc = 0, ""

		return
	}

	sql := runSQL(snap)
	if sql == "" {
		return
	}

	s.sortEdits.bindID, s.sortEdits.bindDoc = 0, ""

	trimmed, _ := app.TrimRun(sql, app.RunOrigin{})
	if trimmed == "" || app.IsResort(trimmed) || app.IsDerive(trimmed) {
		return
	}

	docText := s.Workspace.Tab().SQL
	runID := snap.ID

	go func() {
		origin, ok := app.FindRunOrigin(docText, trimmed)
		if !ok {
			return
		}

		indent := lineIndent(docText, origin)

		s.main(func() {
			if s.editorRun != nil || s.Workspace.DocKey() != docKey || !s.showingOrHolding(runID) {
				return
			}

			s.editorRun = &editorRun{
				id:       runID,
				doc:      docKey,
				sql:      trimmed,
				origin:   origin,
				indent:   indent,
				placed:   true,
				finished: true,
				cleared:  true,
			}
		})
	}()
}

// showingOrHolding reports whether runID is the run currently shown in
// Results or the script run held while one of its statements shows.
func (s *Shell) showingOrHolding(runID int) bool {
	if cur := s.Results.Current(); cur != nil && cur.Snapshot().ID == runID {
		return true
	}

	return s.pick != nil && s.pick.held != nil && s.pick.held.run.Snapshot().ID == runID
}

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
