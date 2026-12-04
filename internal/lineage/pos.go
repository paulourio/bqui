package lineage

import (
	"cmp"
	"slices"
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
// document ('\n' ends a line). It sorts the requests and scans each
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

		for i < end {
			c, size := utf8.DecodeRuneInString(text[i:])
			i += size

			if c == '\n' {
				line, col = line+1, 0

				continue
			}

			col += max(1, utf16.RuneLen(c))
		}

		*r.dst = Pos{Line: i32(line + 1), Column: i32(col + 1)}
	}
}
