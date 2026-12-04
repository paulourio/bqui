package lineageview

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/lineage"
)

// docStmts places each statement on its own lines of a fake document,
// as bqpls/statements reports them.
func docStmts(parts ...string) []lsp.StatementInfo {
	out := make([]lsp.StatementInfo, len(parts))
	line := 0

	for i, p := range parts {
		out[i] = lsp.StatementInfo{
			Range: lsp.Range{Start: lsp.Position{Line: line}},
			Kind:  lsp.StatementKindOther,
			Text:  p,
		}
		line += strings.Count(p, "\n") + 1
	}

	return out
}

// Fixtures: the pictures in docs/lineage.md.
var (
	twoStatements = []string{
		"CREATE TEMP TABLE active AS SELECT id FROM prod.users JOIN prod.events USING (id);",
		"WITH daily AS (SELECT id FROM active), spend AS (SELECT id FROM billing.invoices),\n" +
			"joined AS (SELECT id FROM daily JOIN spend USING (id)) SELECT id FROM joined;",
	}
	controlFlow = []string{
		"IF is_full THEN\n  CREATE TEMP TABLE src AS SELECT id FROM prod.events;\nELSE\n" +
			"  CREATE TEMP TABLE src AS SELECT id FROM prod.recent;\nEND IF;",
		"WHILE i < 3 DO\n  INSERT INTO agg SELECT id FROM agg JOIN src USING (id);\nEND WHILE;",
		"WITH daily AS (SELECT id FROM agg), spend AS (SELECT id FROM billing.invoices),\n" +
			"joined AS (SELECT id FROM daily JOIN spend USING (id)) SELECT id FROM joined;",
		"EXECUTE IMMEDIATE 'SELECT id FROM d.t';",
		"EXECUTE IMMEDIATE sql_var;",
	}
)

func build(t testing.TB, parts ...string) lineage.Graph {
	t.Helper()

	var b lineage.Builder

	g, err := b.Build(context.Background(), docStmts(parts...))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	return g
}

func scene(t testing.TB, parts ...string) *Scene {
	t.Helper()

	sc, err := NewScene(build(t, parts...), time.Unix(0, 0), 1, "")
	if err != nil {
		t.Fatalf("NewScene: %v", err)
	}

	return sc
}

// find is the element titled title, or fails.
func find(t testing.TB, sc *Scene, title string) int32 {
	t.Helper()

	for i := range int32(sc.Len()) {
		if sc.Title(i, NameFull) == title {
			return i
		}
	}

	var all []string
	for i := range int32(sc.Len()) {
		all = append(all, sc.Title(i, NameFull))
	}

	t.Fatalf("no element %q in %q", title, all)

	return -1
}

// flat is a synthetic graph of n top-level tables and frames frames.
func flat(n, frames int) lineage.Graph {
	g := lineage.Graph{Strings: []string{"t"}, Out: make([]int32, n+1)}

	for i := range n {
		g.Nodes = append(g.Nodes, lineage.Node{Key: uint64(i + 1), Kind: lineage.KindTable, Parent: -1, Frame: -1})
	}

	for i := range frames {
		g.Frames = append(g.Frames, lineage.Frame{Key: uint64(1<<40 + i), Kind: lineage.FrameLoop, Parent: -1})
	}

	return g
}

// boxes is a synthetic graph of n boxes with k CTEs each, plus frames
// frames; box b's CTEs follow it.
func boxes(n, k, frames int) lineage.Graph {
	g := flat(0, frames)
	g.Out = []int32{0}

	for b := range n {
		box := int32(len(g.Nodes))
		g.Nodes = append(g.Nodes, lineage.Node{Key: uint64(b+1) << 20, Kind: lineage.KindBox, Parent: -1, Frame: -1, Stmt: int32(b + 1)})

		for c := range k {
			g.Nodes = append(g.Nodes, lineage.Node{Key: uint64(b+1)<<20 + uint64(c+1), Kind: lineage.KindCTE, Parent: box, Frame: -1})
		}
	}

	g.Out = make([]int32, len(g.Nodes)+1)

	return g
}
