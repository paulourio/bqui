package app

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/bq"
)

// Bounds of the search for the object an error names (PlaceRunError).
// Past either, the error is not placed: the results banner still shows it,
// but there is no underline and no row under the editor.
const (
	// maxRefScanBytes is the longest SQL searched for the reference.
	maxRefScanBytes = 256 << 10
	// maxRefCandidates is how many occurrences of the name are resolved.
	maxRefCandidates = 16
)

// trailingAtPos is the " at [L:C]" that ends a BigQuery message.
var trailingAtPos = regexp.MustCompile(`\s*\bat \[\d+:\d+\]\s*$`)

// RunError is a failed run's problem placed in the editor's document.
type RunError struct {
	Problem Problem
	// Line and Column (1-based, Monaco columns) start the underline; 0 when
	// the error is not placed.
	Line, Column int
	// EndLine and EndColumn end it (an object reference); 0 for the word at
	// Line:Column.
	EndLine, EndColumn int
	// Message is Problem.Detail without its trailing "at [L:C]".
	Message string

	hint string // Problem.Hint before the "in the editor" position
}

// Placed reports whether the error has a place in the document.
func (e *RunError) Placed() bool { return e != nil && e.Line > 0 }

// PlaceRunError places p in the document: at its position, else at the
// first reference in sql to the object it names. sql is the text the run
// sent and o where it starts in the document; defProject and defDataset
// resolve partial names as the run did (billing project, default
// dataset). When the position is not where it reads in the document, the
// problem's hint says where it is. That includes a whole-text run with a
// tab before the error: GoogleSQL counts the tab up to the next 8-wide
// stop, Monaco as one column ("at [1:9]", "column 2 in the editor").
func PlaceRunError(p Problem, sql string, o RunOrigin, defProject, defDataset string) RunError {
	e := RunError{Problem: p, Message: trailingAtPos.ReplaceAllString(p.Detail, ""), hint: p.Hint}

	if p.Pos.Line > 0 {
		line, col, ok := DocPos(sql, o, p.Pos)
		if !ok {
			return e
		}

		e.Line, e.Column = line, col
		e.setHint()

		return e
	}

	if at, ok := findObjectRef(sql, p.Object, defProject, defDataset); ok {
		e.Line = o.Line + at.Line + 1
		e.EndLine = e.Line
		e.Column, e.EndColumn = at.Start+1, at.End+1

		if at.Line == 0 {
			e.Column += o.Character
			e.EndColumn += o.Character
		}
	}

	return e
}

// MoveTo moves the error to where the editor underlines it now (edits
// above it shifted it). An error placed at the server's position gets its
// hint rewritten, so the "in the editor" line names the new place.
func (e *RunError) MoveTo(at RunError) {
	e.Line, e.Column, e.EndLine, e.EndColumn = at.Line, at.Column, at.EndLine, at.EndColumn
	if e.Problem.Pos.Line > 0 {
		e.setHint()
	}
}

// setHint adds "Line L, column C in the editor." to the hint when the
// error is not where the server's position reads in the document.
func (e *RunError) setHint() {
	e.Problem.Hint = e.hint
	if e.Line == e.Problem.Pos.Line && e.Column == e.Problem.Pos.Column {
		return
	}

	where := "Line " + strconv.Itoa(e.Line) + ", column " + strconv.Itoa(e.Column) + " in the editor."
	if e.hint != "" {
		where = e.hint + "\n" + where
	}

	e.Problem.Hint = where
}

// findObjectRef finds the first reference in sql to obj (a table, or with
// Table "" a dataset's table), within maxRefScanBytes and
// maxRefCandidates.
func findObjectRef(sql string, obj bq.TableRef, defProject, defDataset string) (ObjectAt, bool) {
	name := obj.Table
	if name == "" {
		name = obj.Dataset
	}

	if name == "" || len(sql) > maxRefScanBytes {
		return ObjectAt{}, false
	}

	lines := strings.Split(sql, "\n")
	line, lineStart := 0, 0

	for i, n := 0, 0; n < maxRefCandidates; n++ {
		j := strings.Index(sql[i:], name)
		if j < 0 {
			return ObjectAt{}, false
		}

		off := i + j
		i = off + len(name)

		for k := strings.IndexByte(sql[lineStart:off], '\n'); k >= 0; k = strings.IndexByte(sql[lineStart:off], '\n') {
			lineStart += k + 1
			line++
		}

		at, ok := objectRefAtLines(lines, sql, line, utf16Units(sql[lineStart:off]), defProject, defDataset)
		if ok && at.Ref.Project == obj.Project && at.Ref.Dataset == obj.Dataset && (obj.Table == "" || at.Ref.Table == obj.Table) {
			return at, true
		}
	}

	return ObjectAt{}, false
}

// EditorNote combines bqpls' local errors and a placed run error for the
// bar under the editor: the run error first, then the local errors not at
// the same place, at most maxListedErrors rows. ok is false when there is
// nothing to show.
func EditorNote(c DocCost, run *RunError) (title string, errs []CostError, more string, ok bool) {
	if !run.Placed() {
		errs, more = c.ErrorList()

		return c.ErrorTitle(), errs, more, c.Errored()
	}

	errs = []CostError{{Line: run.Line, Column: run.Column, Source: "bigquery", Message: run.Message}}
	left := 0

	for _, e := range c.Errors {
		if e.Line == run.Line && e.Column == run.Column {
			continue
		}

		if len(errs) == maxListedErrors {
			left++

			continue
		}

		e.Message = statementPos.ReplaceAllString(e.Message, "")
		errs = append(errs, e)
	}

	left += max(0, c.ErrorCount-len(c.Errors)) // counted but not listed by bqpls

	if left > 0 {
		more = "and " + strconv.Itoa(left) + " more"
	}

	return run.Problem.Title, errs, more, true
}
