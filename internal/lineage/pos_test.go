package lineage

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/paulourio/bqlang/lsp"
)

// docPos is the 1-based line and UTF-16 column of the n-th (1-based)
// occurrence of sub in doc.
func docPos(t *testing.T, doc, sub string, n int) Pos {
	t.Helper()

	off := -1

	for range n {
		i := strings.Index(doc[off+1:], sub)
		if i < 0 {
			t.Fatalf("%q not found %d times", sub, n)
		}

		off += 1 + i
	}

	line, col := 1, 1

	for _, r := range doc[:off] {
		if r == '\n' {
			line, col = line+1, 1

			continue
		}

		col += utf16.RuneLen(r)
	}

	return Pos{Line: int32(line), Column: int32(col)}
}

// nodePos finds the node whose dump name is name.
func nodePos(t *testing.T, g *Graph, name string) Pos {
	t.Helper()

	nodes := names(g)

	for i, n := range nodes {
		if n == name {
			return Pos{Line: g.Nodes[i].Line, Column: g.Nodes[i].Column}
		}
	}

	t.Fatalf("no node %q in\n%s", name, dump(g))

	return Pos{}
}

type posCase struct {
	node, sub string
	n         int
}

func checkPositions(t *testing.T, g *Graph, doc string, cases []posCase) {
	t.Helper()

	for _, c := range cases {
		if got, want := nodePos(t, g, c.node), docPos(t, doc, c.sub, max(c.n, 1)); got != want {
			t.Errorf("%s at %d:%d, want %d:%d (%q)", c.node, got.Line, got.Column, want.Line, want.Column, c.sub)
		}
	}
}

func TestNodePositions(t *testing.T) {
	parts := []string{
		"CREATE TEMP TABLE t AS SELECT '😀é', x FROM src",
		"WITH daily AS (\r\n  SELECT * FROM `p.d.ev`)\r\nSELECT * FROM daily, t",
		"INSERT INTO agg SELECT '😀' AS e FROM t",
		"CALL p.proc()",
		"EXECUTE IMMEDIATE 'SELECT \"😀\" AS e, x FROM lit_t'",
		"FROM s |> INSERT INTO pdst",
	}
	doc := strings.Join(parts, "\n")
	g := buildStmts(t, docStmts(parts...))

	checkPositions(t, &g, doc, []posCase{
		{"src", "src", 1},
		{"1 · CREATE TEMP t", "CREATE TEMP", 1},
		{"temp t", "t AS", 1},
		{"p.d.ev", "`p.d.ev`", 1},
		{"2 · SELECT", "WITH", 1},
		{"2 · SELECT › daily", "daily", 1},
		{"2 · SELECT › SELECT", "SELECT * FROM daily", 1},
		{"<Result 2>", "WITH", 1},
		{"3 · INSERT INTO agg", "INSERT", 1},
		{"agg", "agg", 1},
		{"4 · CALL p.proc", "CALL", 1},
		{"lit_t", "lit_t", 1},
		{"5 · SELECT", "SELECT \"😀", 1},
		{"s", "s |>", 1},
		{"6 · INSERT INTO pdst", "FROM s |>", 1},
		{"pdst", "pdst", 1},
	})
}

// TestPositionsMidLine: a statement that starts mid-line (Character > 0)
// counts its columns from there, on its first line only.
func TestPositionsMidLine(t *testing.T) {
	stmts := []lsp.StatementInfo{
		{Range: lsp.Range{Start: lsp.Position{Line: 0}}, Text: "SELECT 1"},
		{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 10}}, Text: "SELECT x FROM a\nJOIN b USING (id)"},
	}
	doc := "SELECT 1; SELECT x FROM a\nJOIN b USING (id)"
	g := buildStmts(t, stmts)

	checkPositions(t, &g, doc, []posCase{
		{"2 · SELECT", "SELECT", 2},
		{"a", "a\n", 1},
		{"b", "b USING", 1},
	})
}

// TestCRLF: '\r' before '\n' is a character of its line.
func TestCRLF(t *testing.T) {
	doc := "SELECT x\r\nFROM\r\n  crlf_t"
	g := buildStmts(t, docStmts(doc))

	if got := nodePos(t, &g, "crlf_t"); got != (Pos{Line: 3, Column: 3}) {
		t.Fatalf("crlf_t at %d:%d, want 3:3", got.Line, got.Column)
	}
}

// TestLoneCR: a lone '\r' ends a line, as in Monaco and bqlang.
func TestLoneCR(t *testing.T) {
	doc := "SELECT x\rFROM\r  cr_t"
	g := buildStmts(t, docStmts(doc))

	if got := nodePos(t, &g, "cr_t"); got != (Pos{Line: 3, Column: 3}) {
		t.Fatalf("cr_t at %d:%d, want 3:3", got.Line, got.Column)
	}
}

// TestNotePositions: the first dynamic box, the first unparsed statement
// and the cut statement carry positions.
func TestNotePositions(t *testing.T) {
	parts := []string{"SELECT 1", "SELECT * FROM t WHERE x = 'abc", "  CALL p.x()"}
	g := buildStmts(t, docStmts(parts...))

	if g.Notes.FirstUnparsed != (Pos{Line: 2, Column: 1}) || g.Notes.FirstDynamic != (Pos{Line: 3, Column: 3}) {
		t.Fatalf("notes %+v", g.Notes)
	}
}

// runeWalkPositions is resolvePositions' rune-by-rune definition, the
// reference for its line skipping.
func runeWalkPositions(stmts []lsp.StatementInfo, reqs []posReq) {
	for _, r := range reqs {
		st := stmts[r.in]
		text, line, col := st.Text, st.Range.Start.Line, st.Range.Start.Character
		end := max(0, min(int(r.off), len(text)))

		for i := 0; i < end; {
			c, size := utf8.DecodeRuneInString(text[i:])
			i += size

			if c == '\n' || c == '\r' && (i >= len(text) || text[i] != '\n') {
				line, col = line+1, 0

				continue
			}

			col += max(1, utf16.RuneLen(c))
		}

		*r.dst = Pos{Line: i32(line + 1), Column: i32(col + 1)}
	}
}

// TestPositionsMatchRuneWalk: skipping whole lines gives the rune walk's
// positions, for offsets inside runes, past the end and on invalid
// UTF-8 too.
func TestPositionsMatchRuneWalk(t *testing.T) {
	pieces := []string{"a", "SELECT ", "\n", "\r\n", "\r", "é", "😀", "\xff", "\xe2", "\xe2\n", "\t"}
	rng := rand.New(rand.NewPCG(1, 2))

	for trial := range 500 {
		var stmts []lsp.StatementInfo

		for range 1 + rng.IntN(3) {
			var b strings.Builder
			for range rng.IntN(40) {
				b.WriteString(pieces[rng.IntN(len(pieces))])
			}

			stmts = append(stmts, lsp.StatementInfo{
				Range: lsp.Range{Start: lsp.Position{Line: rng.IntN(5), Character: rng.IntN(3)}},
				Text:  b.String(),
			})
		}

		n := rng.IntN(30)
		got, want := make([]Pos, n), make([]Pos, n)
		reqs, refs := make([]posReq, n), make([]posReq, n)

		for k := range n {
			in := rng.IntN(len(stmts))
			off := i32(rng.IntN(len(stmts[in].Text)+3) - 1)
			reqs[k] = posReq{in: i32(in), off: off, dst: &got[k]}
			refs[k] = posReq{in: i32(in), off: off, dst: &want[k]}
		}

		resolvePositions(stmts, reqs)
		runeWalkPositions(stmts, refs)

		for k := range n {
			if got[k] != want[k] {
				t.Fatalf("trial %d: request %+v gives %+v, want %+v (statements %+v)", trial, refs[k], got[k], want[k], stmts)
			}
		}
	}
}
