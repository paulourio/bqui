package lineage

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/paulourio/bqlang/lsp"
)

// posReq asks for the editor position of byte offset off in input in.
type posReq struct {
	in, off int32
	dst     *Pos
}

// resolvePositions fills every request's position: 1-based line and
// 1-based UTF-16 column, counting from the statement's start in the
// document ('\n', "\r\n" and a lone '\r' end a line, as Monaco and
// bqlang count them). It sorts the requests and scans each
// statement's text once.
func resolvePositions(stmts []lsp.StatementInfo, reqs []posReq) {
	slices.SortFunc(reqs, func(a, b posReq) int {
		if c := cmp.Compare(a.in, b.in); c != 0 {
			return c
		}

		return cmp.Compare(a.off, b.off)
	})

	var (
		in        int32 = -1
		i         int
		line, col int
		text      string
	)

	for _, r := range reqs {
		if r.in != in {
			in, i = r.in, 0
			st := stmts[in]
			text, line, col = st.Text, st.Range.Start.Line, st.Range.Start.Character
		}

		end := max(0, min(int(r.off), len(text)))

		// Whole lines at once: a '\n' or '\r' byte is never part of a
		// multi-byte rune, so the rune walk below would reach each one.
		if i < end {
			if n, after := lineBreaks(text, i, end); n > 0 {
				line += n
				i, col = after, 0
			}
		}

		i, col = advance(text, i, end, col)

		*r.dst = Pos{Line: i32(line + 1), Column: i32(col + 1)}
	}
}

// lineBreaks counts the line breaks in text[i:end] and returns the
// offset just past the last one. "\r\n" is one break, and so is a lone
// '\r'; a '\r' at end-1 followed by '\n' in text breaks at the '\n'.
func lineBreaks(text string, i, end int) (n, after int) {
	// Without '\r', the library's vectorized scans count the breaks; a
	// byte loop here ran 2× slower or faster with its code's placement
	// in the binary (2026-12-04, lineBreaks alone, same input).
	if s := text[i:end]; strings.IndexByte(s, '\r') < 0 {
		if n = strings.Count(s, "\n"); n > 0 {
			after = i + strings.LastIndexByte(s, '\n') + 1
		}

		return n, after
	}

	for j := i; j < end; j++ {
		switch text[j] {
		case '\n':
			n, after = n+1, j+1
		case '\r':
			if j+1 < len(text) && text[j+1] == '\n' {
				continue
			}

			n, after = n+1, j+1
		}
	}

	return n, after
}

// advance walks text from i to end, which holds no line break, adding each
// rune's UTF-16 length to col (1 for an invalid byte). It returns the
// new offset, past end when end falls inside a rune, and column.
func advance(text string, i, end, col int) (int, int) {
	for i < end {
		if text[i] < utf8.RuneSelf {
			i, col = i+1, col+1

			continue
		}

		c, size := utf8.DecodeRuneInString(text[i:])
		i += size
		col += max(1, utf16.RuneLen(c))
	}

	return i, col
}
