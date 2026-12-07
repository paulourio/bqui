package app

import (
	"strings"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// A sort of a script statement's result edits that statement inside the
// script in the editor. Each edit leaves a new text of the run; the
// statements' positions (GoogleSQL positions in the SQL the run sent)
// reach it through the chain of edits that made it.

// MaxEditSteps bounds a text's chain of edits: a text made by more sorts
// than this no longer maps the run's statements (a statement's sort edit
// then says the query no longer holds it; Go to Statement falls back to
// the run's first position).
const MaxEditSteps = 32

// Refusals of a statement's sort edit.
const (
	ReasonStatementInLoop      = "the statement runs in a loop"
	ReasonStatementInProcedure = "the statement runs in a called procedure"
	ReasonStatementDynamic     = "the statement is dynamic SQL (EXECUTE IMMEDIATE)"
	ReasonStatementMoved       = "the query no longer holds the statement the run sent"
)

// EditSteps are the edits that made a text from the SQL a run sent, in
// order; each step's edits are sorted, in the coordinates of the text
// before it.
type EditSteps [][]sqlorder.Edit

// Then is s followed by one more step (a new slice), or false past
// MaxEditSteps.
func (s EditSteps) Then(step []sqlorder.Edit) (EditSteps, bool) {
	if len(s) >= MaxEditSteps {
		return nil, false
	}

	out := make(EditSteps, 0, len(s)+1)

	return append(append(out, s...), step), true
}

// Map maps a byte offset of the sent SQL to the edited text. An
// insertion at the offset goes inside a span the offset ends (start
// false) and after one it starts; an offset inside a replaced range lands
// at that range's edge in the new text.
func (s EditSteps) Map(off int, start bool) int {
	for _, step := range s {
		off = mapStep(step, off, start)
	}

	return off
}

// mapStep maps off through one step's sorted edits.
func mapStep(step []sqlorder.Edit, off int, start bool) int {
	shift := 0

	for _, e := range step {
		delta := len(e.Text) - (e.End - e.Start)

		switch {
		case off > e.End, off == e.End && (e.Start < e.End || !start):
			shift += delta
		case off > e.Start: // inside a replaced range
			if start {
				return e.Start + shift
			}

			return e.Start + len(e.Text) + shift
		default:
			return off + shift
		}
	}

	return off + shift
}

// SQLPosOffset is the byte offset of GoogleSQL position p in sql: the
// inverse of googleSQLPos.
func SQLPosOffset(sql string, p SQLPos) (int, bool) {
	if p.Line < 1 || p.Column < 1 {
		return 0, false
	}

	start := 0

	for range p.Line - 1 {
		i := strings.IndexByte(sql[start:], '\n')
		if i < 0 {
			return 0, false
		}

		start += i + 1
	}

	col := 1

	for i, r := range sql[start:] {
		if col == p.Column {
			return start + i, true
		}

		if col > p.Column || r == '\n' {
			return 0, false
		}

		if r == '\t' {
			col = (col-1)/googleSQLTab*googleSQLTab + googleSQLTab + 1
		} else {
			col++
		}
	}

	if col == p.Column {
		return len(sql), true
	}

	return 0, false
}

// StatementSpan is where statement st is in text, a text the run's sql
// became through steps: the byte span [start, end). It is found only
// when sql holds the statement's text at its position.
func StatementSpan(sql string, steps EditSteps, text string, st Statement) (start, end int, ok bool) {
	from, ok := SQLPosOffset(sql, st.Pos)
	if !ok || st.TextCut || st.Text == "" || !strings.HasPrefix(sql[from:], st.Text) {
		return 0, 0, false
	}

	start, end = steps.Map(from, true), steps.Map(from+len(st.Text), false)
	if start < 0 || end > len(text) || start > end {
		return 0, 0, false
	}

	return start, end, true
}

// DynamicSQLProcedure is the procedureId BigQuery gives the leaf frame
// of a statement EXECUTE IMMEDIATE runs (live check 2026-12-06).
const DynamicSQLProcedure = "Dynamic SQL"

// StatementEditRefusal is why statement i of s cannot take a sort edit
// ("": it can): one the script runs several times, or one inside a
// called procedure, has no single place in the query to edit.
func StatementEditRefusal(s Script, i int) string {
	st := s.Statements[i]

	switch {
	case st.Procedure == DynamicSQLProcedure:
		return ReasonStatementDynamic
	case st.Procedure != "":
		return ReasonStatementInProcedure
	case runsRepeatedly(s, st.Key()):
		return ReasonStatementInLoop
	}

	return ""
}

// runsRepeatedly reports a key more than one statement of s has.
func runsRepeatedly(s Script, key StatementKey) bool {
	n := 0

	for _, st := range s.Statements {
		if st.Key() == key {
			if n++; n > 1 {
				return true
			}
		}
	}

	return false
}
