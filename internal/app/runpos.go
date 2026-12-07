package app

import (
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/paulourio/bqui/internal/store"
)

// googleSQLTab is the tab stop GoogleSQL uses for error columns.
const googleSQLTab = 8

// RunOrigin is where the SQL a run sends starts in the editor's document
// (0-based line, UTF-16 character: LSP and Monaco offsets).
type RunOrigin struct{ Line, Character int }

// TrimRun trims sql as a run does (strings.TrimSpace) and moves origin
// past the leading whitespace it removed.
func TrimRun(sql string, o RunOrigin) (string, RunOrigin) {
	rest := strings.TrimLeftFunc(sql, unicode.IsSpace)

	for _, r := range sql[:len(sql)-len(rest)] {
		if r == '\n' {
			o.Line++
			o.Character = 0

			continue
		}

		o.Character += utf16.RuneLen(r)
	}

	return strings.TrimRightFunc(rest, unicode.IsSpace), o
}

// DocPos maps a GoogleSQL position in sql (1-based line; 1-based column
// counting one per code point, with 8-wide tab stops) to a 1-based
// document line and Monaco column (UTF-16 + 1), given where sql starts in
// the document. A column just past the line's end is valid. ok is false
// when the position is outside sql.
func DocPos(sql string, o RunOrigin, p SQLPos) (line, column int, ok bool) {
	if p.Line < 1 || p.Column < 1 {
		return 0, 0, false
	}

	text, ok := lineOf(sql, p.Line-1)
	if !ok {
		return 0, 0, false
	}

	col, units, found := 1, 0, false

	for _, r := range text {
		next := col + 1
		if r == '\t' {
			next = (col-1)/googleSQLTab*googleSQLTab + googleSQLTab + 1
		}

		if p.Column < next { // p.Column is this rune (a tab spans several)
			found = true

			break
		}

		col, units = next, units+utf16.RuneLen(r)
	}

	if !found && p.Column != col {
		return 0, 0, false // past the end of the line
	}

	column = units + 1
	if p.Line == 1 {
		column += o.Character
	}

	return o.Line + p.Line, column, true
}

// FindRunOrigin is where sql, a run's SQL, starts in doc, the editor's
// text: found only when sql occurs in doc exactly once. False for an
// empty sql, no match, two matches, or a doc over store.MaxQueryBytes.
// Linear in doc; called off the main thread.
func FindRunOrigin(doc, sql string) (RunOrigin, bool) {
	if sql == "" || len(doc) > store.MaxQueryBytes {
		return RunOrigin{}, false
	}

	i := strings.Index(doc, sql)
	if i < 0 || strings.Contains(doc[i+1:], sql) {
		return RunOrigin{}, false
	}

	start := strings.LastIndexByte(doc[:i], '\n') + 1
	o := RunOrigin{Line: strings.Count(doc[:i], "\n")}

	for _, r := range doc[start:i] {
		o.Character += utf16.RuneLen(r)
	}

	return o, true
}

// googleSQLPos is the GoogleSQL position of the byte offset off in sql
// (the inverse of DocPos with a zero origin).
func googleSQLPos(sql string, off int) SQLPos {
	off = min(max(off, 0), len(sql))
	start := strings.LastIndexByte(sql[:off], '\n') + 1
	col := 1

	for _, r := range sql[start:off] {
		if r == '\t' {
			col = (col-1)/googleSQLTab*googleSQLTab + googleSQLTab + 1
		} else {
			col++
		}
	}

	return SQLPos{Line: strings.Count(sql[:off], "\n") + 1, Column: col}
}

// OffsetAt returns the byte offset of a 0-based line and UTF-16 character
// in text. ok is false when the position is outside text.
func OffsetAt(text string, line, character int) (int, bool) {
	if line < 0 || character < 0 {
		return 0, false
	}

	start := 0

	for range line {
		i := strings.IndexByte(text[start:], '\n')
		if i < 0 {
			return 0, false
		}

		start += i + 1
	}

	end := len(text)
	if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
		end = start + i
	}

	units := 0

	for i, r := range text[start:end] {
		if units == character {
			return start + i, true
		}

		if units > character {
			return 0, false // inside a surrogate pair
		}

		units += utf16.RuneLen(r)
	}

	if units == character {
		return end, true
	}

	return 0, false
}

// lineOf is the i-th (0-based) line of text, without its "\r\n" or "\n".
func lineOf(text string, i int) (string, bool) {
	for range i {
		j := strings.IndexByte(text, '\n')
		if j < 0 {
			return "", false
		}

		text = text[j+1:]
	}

	if j := strings.IndexByte(text, '\n'); j >= 0 {
		text = text[:j]
	}

	return strings.TrimSuffix(text, "\r"), true
}

// utf16Units is the UTF-16 length of s.
func utf16Units(s string) int {
	n := 0

	for _, r := range s {
		n += utf16.RuneLen(r)
	}

	return n
}

// ByteDocPos maps byte offset off in sql to a document position (0-based
// line, UTF-16 character: LSP and Monaco offsets), given where sql starts
// in the document. off is clamped to sql.
func ByteDocPos(sql string, o RunOrigin, off int) (line, character int) {
	line, character = o.Line, o.Character

	end := max(0, min(off, len(sql)))

	for i, r := range sql[:end] {
		// '\n' and a lone '\r' end a line, as in Monaco; the '\r' of
		// "\r\n" counts as a character of its line.
		if r == '\n' || r == '\r' && (i+1 >= len(sql) || sql[i+1] != '\n') {
			line++
			character = 0

			continue
		}

		character += utf16.RuneLen(r)
	}

	return line, character
}
