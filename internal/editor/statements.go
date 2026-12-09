package editor

import "github.com/paulourio/bqlang/lsp"

// StatementAt picks the statement containing the cursor (0-based UTF-16
// line/character). When the cursor is between statements (e.g. after a
// trailing semicolon) it picks the nearest statement that starts before it,
// and before the first statement it picks the first one.
func StatementAt(sts []lsp.StatementInfo, line, char int) (lsp.StatementInfo, bool) {
	index := StatementIndexAt(sts, line, char)
	if index < 0 {
		return lsp.StatementInfo{}, false
	}
	return sts[index], true
}

// StatementIndexAt returns the index of the cursor's statement, or -1 for
// an empty document. bqpls uses this index in its documentTables reply.
func StatementIndexAt(sts []lsp.StatementInfo, line, char int) int {
	if len(sts) == 0 {
		return -1
	}

	before := func(a, b lsp.Position) bool {
		return a.Line < b.Line || (a.Line == b.Line && a.Character <= b.Character)
	}

	cur := lsp.Position{Line: line, Character: char}
	best := 0

	for i, s := range sts {
		if !before(s.Range.Start, cur) {
			break
		}

		best = i

		if before(cur, s.Range.End) {
			return i
		}
	}

	return best
}
