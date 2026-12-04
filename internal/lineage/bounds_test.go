package lineage

import (
	"fmt"
	"strings"
	"testing"
)

// padded is a statement of exactly n bytes reading table name.
func padded(name string, n int) string {
	s := "SELECT x FROM " + name

	return s + strings.Repeat(" ", n-len(s))
}

func TestDocBytesBound(t *testing.T) {
	half := MaxDocBytes / 2

	g := buildStmts(t, docStmts(padded("a", half), padded("b", MaxDocBytes-half)))
	if g.Notes.Cut != CutNone || len(g.Nodes) != 6 {
		t.Fatalf("a document of exactly MaxDocBytes: cut %v, %d nodes", g.Notes.Cut, len(g.Nodes))
	}

	g = buildStmts(t, docStmts(padded("a", half), padded("b", MaxDocBytes-half+1)))
	if g.Notes.Cut != CutDocBytes || g.Notes.CutStmt != 2 || g.Notes.CutAt != (Pos{Line: 2, Column: 1}) {
		t.Fatalf("over MaxDocBytes: %+v", g.Notes)
	}

	if dump(&g) != `nodes
  a
  1 · SELECT
  <Result>
edges
  a -> 1 · SELECT
  1 · SELECT -> <Result>
notes
  dynamic 0, unparsed 0, cut the 1 MiB document limit at 2
` {
		t.Fatalf("the part before the cut:\n%s", dump(&g))
	}
}

// inserts is n statements of 3 nodes and 2 edges each.
func inserts(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("INSERT INTO w%d SELECT x FROM r%d", i, i)
	}

	return out
}

func TestNodesBound(t *testing.T) {
	under := buildStmts(t, docStmts(append(inserts(666), "SELECT 1")...))
	if under.Notes.Cut != CutNone || len(under.Nodes) != MaxNodes {
		t.Fatalf("control: cut %v, %d nodes", under.Notes.Cut, len(under.Nodes))
	}

	over := buildStmts(t, docStmts(append(inserts(666), "SELECT x FROM xx")...))
	if over.Notes.Cut != CutNodes || over.Notes.CutStmt != 667 || len(over.Nodes) != 1998 {
		t.Fatalf("cross: %+v, %d nodes", over.Notes, len(over.Nodes))
	}

	if over.Notes.CutAt != (Pos{Line: 667, Column: 1}) {
		t.Fatalf("cut at %+v", over.Notes.CutAt)
	}
}

// denseWith is a 60-entry WITH where entry i reads every earlier entry:
// 63 nodes and 1,772 edges.
func denseWith(tag string) string {
	var b strings.Builder

	b.WriteString("WITH ")

	for i := range 60 {
		if i > 0 {
			b.WriteString(", ")
		}

		fmt.Fprintf(&b, "%s%d AS (SELECT 1 AS x", tag, i)

		for j := range i {
			if j == 0 {
				b.WriteString(" FROM ")
			} else {
				b.WriteString(", ")
			}

			fmt.Fprintf(&b, "%s%d", tag, j)
		}

		b.WriteString(")")
	}

	fmt.Fprintf(&b, " SELECT x FROM %s59", tag)

	return b.String()
}

// wide is a query reading n tables: n+1 edges.
func wide(n int) string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("wt%d", i)
	}

	return "SELECT 1 FROM " + strings.Join(names, ", ")
}

func TestEdgesBound(t *testing.T) {
	base := []string{denseWith("a"), denseWith("b")}

	if g := buildStmts(t, docStmts(base...)); len(g.Adj) != 2*1772 {
		t.Fatalf("two dense WITHs: %d edges, want %d", len(g.Adj), 2*1772)
	}

	// 456 edges are left: two queries of 227 reads take 228 each.
	under := buildStmts(t, docStmts(append(base, wide(227), wide(227))...))
	if under.Notes.Cut != CutNone || len(under.Adj) != MaxEdges {
		t.Fatalf("control: cut %v, %d edges", under.Notes.Cut, len(under.Adj))
	}

	// One read more: the last query draws its box, result and 226 reads,
	// and folds the other 2 into one node (226 + 1 + 1 = 228 edges).
	over := buildStmts(t, docStmts(append(base, wide(227), wide(228))...))
	if over.Notes.Cut != CutEdges || over.Notes.CutStmt != 4 || len(over.Adj) != MaxEdges ||
		!hasTitle(&over, "+2 more tables") || stmtBox(&over, 4) < 0 {
		t.Fatalf("cross: %+v\n%d edges", over.Notes, len(over.Adj))
	}
}

// chain is a WITH of n entries, each reading the one before.
func chain(n int) string {
	var b strings.Builder

	b.WriteString("WITH c0 AS (SELECT x FROM src)")

	for i := 1; i < n; i++ {
		fmt.Fprintf(&b, ", c%d AS (SELECT x FROM c%d)", i, i-1)
	}

	fmt.Fprintf(&b, " SELECT x FROM c%d", n-1)

	return b.String()
}

func TestCTEFold(t *testing.T) {
	count := func(g *Graph, kind NodeKind) (n int, last string) {
		for i := range g.Nodes {
			if g.Nodes[i].Kind == kind {
				n++
				last = g.Title(i)
			}
		}

		return n, last
	}

	g := buildStmts(t, docStmts(chain(MaxCTEs)))
	if n, _ := count(&g, KindCTE); n != MaxCTEs {
		t.Fatalf("%d CTEs drew %d CTE nodes", MaxCTEs, n)
	}

	if n, _ := count(&g, KindMore); n != 0 {
		t.Fatal("exactly MaxCTEs CTEs drew a more node")
	}

	for _, c := range []struct {
		n    int
		more string
	}{{MaxCTEs + 1, "+1 more"}, {5000, "+4700 more"}} {
		g := buildStmts(t, docStmts(chain(c.n)))
		if g.Notes.Cut != CutNone {
			t.Fatalf("%d CTEs: cut %v", c.n, g.Notes.Cut)
		}

		ctes, _ := count(&g, KindCTE)
		more, title := count(&g, KindMore)

		if ctes != MaxCTEs || more != 1 || title != c.more {
			t.Fatalf("%d CTEs: %d CTE nodes, %d more nodes %q", c.n, ctes, more, title)
		}

		// The more node feeds the final query, which feeds the result.
		if len(g.Nodes) != 1+1+MaxCTEs+1+1+1 {
			t.Fatalf("%d CTEs: %d nodes", c.n, len(g.Nodes))
		}
	}
}

func TestTextBoundInGraph(t *testing.T) {
	long := strings.Repeat("n", 2000)
	g := buildSQL(t, "SELECT x FROM `"+long+"`")

	if got := g.Title(0); len([]rune(got)) != MaxLabel {
		t.Fatalf("title has %d runes", len([]rune(got)))
	}

	if s := g.Strings[g.Nodes[0].Name]; len(s) != MaxText+len("…") {
		t.Fatalf("stored name has %d bytes", len(s))
	}
}
