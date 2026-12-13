package editor

import (
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqlang/lsp"
)

// StatementAt picks the statement containing the cursor (0-based UTF-16
// line/character) in text, the document bqpls split into sts. Between two
// statements, a cursor on the line the first one ends on (after its
// semicolon), or on a blank line below it, picks that statement; a cursor
// on a comment line below it, or on the next statement's line before it
// starts, picks the next one, which bqlang's ranges leave the leading
// comments out of. Before the first statement it picks the first one, past
// the last one the last. A document without statements (empty, or only
// comments) picks none.
func StatementAt(sts []lsp.StatementInfo, text string, line, char int) (lsp.StatementInfo, bool) {
	index := StatementIndexAt(sts, line, char)
	if index < 0 {
		return lsp.StatementInfo{}, false
	}

	if index+1 < len(sts) && leadsNext(text, sts[index].Range.End, sts[index+1].Range.Start, lsp.Position{Line: line, Character: char}) {
		index++
	}

	return sts[index], true
}

// StatementIndexAt returns the index of the cursor's statement, or -1 for
// an empty document. bqpls uses this index in its documentTables reply.
// Between statements it picks the nearest one that starts before the
// cursor; StatementAt also reads the text between them.
func StatementIndexAt(sts []lsp.StatementInfo, line, char int) int {
	if len(sts) == 0 {
		return -1
	}

	cur := lsp.Position{Line: line, Character: char}
	best := 0

	for i, s := range sts {
		if !posBefore(s.Range.Start, cur) {
			break
		}

		best = i

		if posBefore(cur, s.Range.End) {
			return i
		}
	}

	return best
}

// posBefore reports a <= b.
func posBefore(a, b lsp.Position) bool {
	return a.Line < b.Line || (a.Line == b.Line && a.Character <= b.Character)
}

// leadsNext reports whether cur, past a statement that ends at end and
// before the next one, which starts at next, belongs to the next one: it
// is on a line below end's, and on next's line or on a line a comment in
// the gap covers. A text that does not hold the positions gives false.
func leadsNext(text string, end, next, cur lsp.Position) bool {
	if cur.Line <= end.Line || !posBefore(cur, next) || posBefore(cur, end) {
		return false
	}

	if cur.Line == next.Line {
		return true
	}

	from, ok := byteOffset(text, end.Line, end.Character)
	if !ok {
		return false
	}

	to, ok := byteOffset(text, next.Line, next.Character)
	if !ok || to < from {
		return false
	}

	return commentOnLine(text[from:to], end.Line, cur.Line)
}

// commentOnLine reports whether a comment in gap, the text between two
// statements that starts on line first, covers line want. The gap holds
// only white space, semicolons and comments.
func commentOnLine(gap string, first, want int) bool {
	line := first

	for i := 0; i < len(gap); {
		switch {
		case gap[i] == '\n':
			line++
			i++
		case strings.HasPrefix(gap[i:], "--") || gap[i] == '#':
			if line == want {
				return true
			}

			n := strings.IndexByte(gap[i:], '\n')
			if n < 0 {
				return false
			}

			i += n
		case strings.HasPrefix(gap[i:], "/*"):
			n := strings.Index(gap[i+2:], "*/")
			if n < 0 {
				n = len(gap) - i - 2
			}

			lines := strings.Count(gap[i:i+2+n], "\n")
			if want >= line && want <= line+lines {
				return true
			}

			line += lines
			i += min(len(gap)-i, 2+n+2)
		default:
			i++
		}
	}

	return false
}

// OnlyComments reports whether text holds no statement: only white space,
// semicolons and comments (an empty text too). Run Statement at Cursor
// then runs nothing, as for an empty document.
func OnlyComments(text string) bool {
	for i := 0; i < len(text); {
		switch c := text[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' || c == ';':
			i++
		case strings.HasPrefix(text[i:], "--") || c == '#':
			n := strings.IndexByte(text[i:], '\n')
			if n < 0 {
				return true
			}

			i += n
		case strings.HasPrefix(text[i:], "/*"):
			n := strings.Index(text[i+2:], "*/")
			if n < 0 {
				return true // an unclosed comment runs to the end
			}

			i += 2 + n + 2
		default:
			return false
		}
	}

	return true
}

// byteOffset is the byte offset of a 0-based line and UTF-16 character in
// text; ok is false when text does not hold the position.
func byteOffset(text string, line, char int) (int, bool) {
	if line < 0 || char < 0 {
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

	units := 0

	for i := start; i < len(text); {
		if units == char {
			return i, true
		}

		if text[i] == '\n' || units > char {
			return 0, false
		}

		r, size := utf8.DecodeRuneInString(text[i:])
		units += runeLen16(r)
		i += size
	}

	return len(text), units == char
}
