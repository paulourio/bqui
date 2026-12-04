package lineage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/paulourio/bqui/internal/workload"
)

// Regression tests for the chain A review (2026-12-03), one per finding.

// hasTitle reports a node whose title is title.
func hasTitle(g *Graph, title string) bool { return nodeIndex(g, title) >= 0 }

func nodeIndex(g *Graph, title string) int {
	for i := range g.Nodes {
		if g.Title(i) == title {
			return i
		}
	}

	return -1
}

// reaches reports whether node a reaches node b.
func reaches(g *Graph, a, b int) bool {
	if a < 0 || b < 0 {
		return false
	}

	seen := map[int]bool{a: true}
	stack := []int{a}

	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if x == b {
			return true
		}

		for _, d := range g.Edges(x) {
			if !seen[int(d)] {
				seen[int(d)] = true
				stack = append(stack, int(d))
			}
		}
	}

	return false
}

// M1: each SELECT (each set-operation arm) has its own range variables.
func TestReviewUnionArmRanges(t *testing.T) {
	cases := []struct{ sql, table string }{
		{"SELECT id FROM ds.t AS x UNION ALL SELECT id FROM x.y", "x.y"},
		{"SELECT id FROM raw.events UNION ALL SELECT id FROM events.backfill", "events.backfill"},
		{"WITH c AS (SELECT id FROM ds.t AS x UNION ALL SELECT id FROM x.y) SELECT id FROM c", "x.y"},
	}

	for _, c := range cases {
		g := buildSQL(t, c.sql)
		if !hasTitle(&g, c.table) {
			t.Errorf("%s: no table %s\n%s", c.sql, c.table, dump(&g))
		}
	}

	// A correlated subquery still sees the enclosing SELECT's alias.
	g := buildSQL(t, "SELECT (SELECT COUNT(*) FROM o.items) AS n FROM orders o")
	if !slices.Equal(names(&g), []string{"orders", "1 · SELECT", "<Result>"}) {
		t.Errorf("correlated array scan:\n%s", dump(&g))
	}
}

// M2: when some way through a frame does not write a name, the version
// from before the frame stays upstream of later reads.
func TestReviewPreFrameVersion(t *testing.T) {
	cases := []struct{ name, sql, src string }{
		{"IF without ELSE", `CREATE TEMP TABLE t AS SELECT x FROM src_a;
IF c THEN CREATE OR REPLACE TEMP TABLE t AS SELECT x FROM src_b; END IF;
SELECT x FROM t`, "src_a"},
		{"CASE without ELSE", `CREATE TEMP TABLE t AS SELECT x FROM src_a;
CASE k WHEN 1 THEN CREATE OR REPLACE TEMP TABLE t AS SELECT x FROM src_b; WHEN 2 THEN CREATE OR REPLACE TEMP TABLE t AS SELECT x FROM src_c; END CASE;
SELECT x FROM t`, "src_a"},
		{"handler that writes nothing", `CREATE TEMP TABLE t AS SELECT x FROM src_a;
BEGIN CREATE OR REPLACE TEMP TABLE t AS SELECT x FROM src_b; EXCEPTION WHEN ERROR THEN SELECT 1; END;
SELECT x FROM t`, "src_a"},
	}

	for _, c := range cases {
		g := buildSQL(t, c.sql)
		if !reaches(&g, nodeIndex(&g, c.src), nodeIndex(&g, "<Result>")) {
			t.Errorf("%s: %s is not upstream of the result\n%s", c.name, c.src, dump(&g))
		}

		if !reaches(&g, nodeIndex(&g, "src_b"), nodeIndex(&g, "<Result>")) {
			t.Errorf("%s: src_b is not upstream of the result\n%s", c.name, dump(&g))
		}
	}

	// Control: IF with ELSE writing in both lanes keeps the old version
	// out of the final read.
	g := buildSQL(t, `CREATE TEMP TABLE t AS SELECT x FROM src_a;
IF c THEN CREATE OR REPLACE TEMP TABLE t AS SELECT x FROM src_b;
ELSE CREATE OR REPLACE TEMP TABLE t AS SELECT x FROM src_c; END IF;
SELECT x FROM t`)
	if reaches(&g, nodeIndex(&g, "src_a"), nodeIndex(&g, "<Result>")) {
		t.Errorf("both lanes write t, yet src_a is upstream of the result\n%s", dump(&g))
	}
}

// M7: an in-place write's new version derives from the old one; a
// replacing write starts without it.
func TestReviewInPlaceWrites(t *testing.T) {
	for _, write := range []string{
		"INSERT INTO agg SELECT x FROM b",
		"UPDATE agg SET x = 1 FROM b WHERE TRUE",
		"MERGE agg USING b ON FALSE WHEN NOT MATCHED THEN INSERT ROW",
		"DELETE FROM agg WHERE x IN (SELECT x FROM b)",
		"FROM b |> INSERT INTO agg",
		"LOAD DATA INTO agg FROM FILES (format = 'CSV', uris = ['gs://b'])",
	} {
		g := buildSQL(t, "INSERT INTO agg SELECT x FROM a;\n"+write+";\nSELECT x FROM agg")
		if !reaches(&g, nodeIndex(&g, "a"), nodeIndex(&g, "<Result>")) {
			t.Errorf("%s: a is not upstream of the result\n%s", write, dump(&g))
		}

		// No read edge from the old version into the box.
		if box := stmtBox(&g, 2); box < 0 || slices.Contains(g.Edges(nodeIndex(&g, "agg")), int32(box)) {
			t.Errorf("%s: agg reads into box 2\n%s", write, dump(&g))
		}
	}

	for _, write := range []string{
		"CREATE OR REPLACE TABLE agg AS SELECT x FROM b",
		"TRUNCATE TABLE agg",
		"LOAD DATA OVERWRITE agg FROM FILES (format = 'CSV', uris = ['gs://b'])",
	} {
		g := buildSQL(t, "INSERT INTO agg SELECT x FROM a;\n"+write+";\nSELECT x FROM agg")
		if reaches(&g, nodeIndex(&g, "a"), nodeIndex(&g, "<Result>")) {
			t.Errorf("%s replaces agg, yet a is upstream of the result\n%s", write, dump(&g))
		}
	}
}

// L3: a table read by a CTE and the final query points at its first
// read in the source, the CTE's.
func TestReviewFirstReadPosition(t *testing.T) {
	doc := "WITH a AS (SELECT x FROM t1) SELECT x FROM a JOIN t1 USING (id)"
	g := buildStmts(t, docStmts(doc))

	checkPositions(t, &g, doc, []posCase{{"t1", "t1", 1}})
}

// L9: the graph's strings are copies, so a kept graph does not pin the
// statement texts.
func TestReviewStringsAreCopies(t *testing.T) {
	text := "IF (SELECT COUNT(*) FROM t) > 0 THEN SELECT 1 FROM u; END IF" + strings.Repeat(" ", 1<<16)
	g := buildStmts(t, docStmts(text))

	lo := uintptr(unsafe.Pointer(unsafe.StringData(text)))
	hi := lo + uintptr(len(text))

	for i, s := range g.Strings {
		if p := uintptr(unsafe.Pointer(unsafe.StringData(s))); s != "" && p >= lo && p < hi {
			t.Errorf("Strings[%d] %q points into the statement text", i, s)
		}
	}
}

// L1: a read that sees a write made earlier in the same iteration gets
// no ↻; a read before the loop's first write does.
func TestReviewLoopBadge(t *testing.T) {
	g := buildSQL(t, `LOOP
  CREATE OR REPLACE TEMP TABLE t AS SELECT 1 AS x;
  INSERT INTO o SELECT x FROM t;
  INSERT INTO t SELECT 2;
END LOOP`)

	if box := stmtBox(&g, 3); box < 0 || g.Nodes[box].Flags&FlagLoop != 0 {
		t.Errorf("box 3 reads this iteration's t, yet has ↻\n%s", dump(&g))
	}

	g = buildSQL(t, `LOOP
  INSERT INTO o SELECT x FROM t;
  CREATE OR REPLACE TEMP TABLE t AS SELECT 1 AS x;
END LOOP`)

	if box := stmtBox(&g, 2); box < 0 || g.Nodes[box].Flags&FlagLoop == 0 {
		t.Errorf("box 2 reads the previous iteration's t, yet has no ↻\n%s", dump(&g))
	}
}

// L5, L6: nested TVF arguments count as depth; a flat JOIN list does
// not.
func TestReviewWalkDepth(t *testing.T) {
	tvfs := func(n int) string {
		return "SELECT x FROM " + strings.Repeat("f(TABLE ", n) + "t" + strings.Repeat(")", n)
	}

	if f := parse(tvfs(1200)); f.cut != CutDepth {
		t.Errorf("1,200 nested TVFs: cut %v, want the depth bound", f.cut)
	}

	if f := parse(tvfs(100)); f.cut != CutNone || len(f.units) != 1 || len(f.units[0].reads) != 1 {
		t.Errorf("100 nested TVFs: cut %v", f.cut)
	}

	var b strings.Builder

	b.WriteString("SELECT 1 FROM t0 AS a0")

	for i := 1; i < 3000; i++ {
		fmt.Fprintf(&b, " JOIN t%d USING (id)", i)
	}

	b.WriteString(", a0.items")

	f := parse(b.String())
	if f.cut != CutNone || len(f.units) != 1 || len(f.units[0].reads) != 3000 {
		t.Fatalf("3,000 joined tables: cut %v, %d units", f.cut, len(f.units))
	}

	if r := f.units[0].reads; r[0].name != "t0" || r[2999].name != "t2999" {
		t.Errorf("reads out of source order: %s … %s", r[0].name, r[2999].name)
	}
}

// L4: an ELSE lane points at the ELSE keyword, not at a word in a
// comment.
func TestReviewElseLanePosition(t *testing.T) {
	doc := strings.Join([]string{
		"IF a THEN SELECT 1 FROM x1; -- or else",
		"ELSE /* else */ -- otherwise else",
		"  SELECT 1 FROM x2; END IF;",
		"CASE WHEN b THEN SELECT 1 FROM y1; # else",
		"ELSE SELECT 1 FROM y2; END CASE",
	}, "\n")
	g := buildSQL(t, doc)

	want := []Pos{docPos(t, doc, "ELSE /*", 1), docPos(t, doc, "ELSE SELECT", 1)}

	var got []Pos

	for i, f := range g.Frames {
		if g.FrameTitle(i) == "ELSE" {
			got = append(got, Pos{Line: f.Line, Column: f.Column})
		}
	}

	if !slices.Equal(got, want) {
		t.Errorf("ELSE lanes at %v, want %v", got, want)
	}
}

// M6: a build reaches nothing past the statement where a bound stops it
// (it parses at most one batch past it): its parse count and memo hold
// the statements up to the cut.
func TestReviewParseStopsAtCut(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(workload.Big()), "\n")

	var b Builder

	g := mustBuild(t, &b, docStmts(lines...))
	if g.Notes.Cut != CutNodes || g.Notes.Parsed != int(g.Notes.CutStmt) {
		t.Fatalf("cut %v at %d after %d parses, want one parse per statement up to the cut", g.Notes.Cut, g.Notes.CutStmt, g.Notes.Parsed)
	}

	if len(b.memo) != g.Notes.Parsed {
		t.Fatalf("memo holds %d statements, want %d", len(b.memo), g.Notes.Parsed)
	}

	t.Logf("3,000 statements: %d parses, cut at %d", g.Notes.Parsed, g.Notes.CutStmt)
}

// L7: a merge that crosses the node bound cuts at its IF, and nothing
// after the cut counts as unparsed.
func TestReviewMergeCutNotes(t *testing.T) {
	parts := append(inserts(662), "SELECT 1", "SELECT 1", `IF c THEN CREATE TEMP TABLE t AS SELECT 1 AS x; SELECT x FROM t;
ELSE CREATE TEMP TABLE t AS SELECT 2 AS x; SELECT x FROM t; CREATE TEMP TABLE z AS SELECT 3 AS x; END IF`, "SELEC 1 FROM broken")
	g := buildStmts(t, docStmts(parts...))

	if g.Notes.Cut != CutNodes || g.Notes.Unparsed != 0 || g.Notes.CutStmt != 665 ||
		g.Notes.CutAt != (Pos{Line: 665, Column: 1}) {
		t.Fatalf("notes %+v, want the node bound at the IF (665) and nothing unparsed", g.Notes)
	}
}

// L2: a statement over the parser's 1 MiB counts as unparsed, costs no
// parse, and the rest builds; one of exactly 1 MiB parses and draws.
func TestReviewStatementOverLimit(t *testing.T) {
	over := padded("big", MaxDocBytes+1)

	var b Builder

	g := mustBuild(t, &b, docStmts("SELECT x FROM before", over, "SELECT x FROM after"))
	if !hasTitle(&g, "before") || !hasTitle(&g, "after") || g.Notes.Unparsed != 1 ||
		g.Notes.FirstUnparsed != (Pos{Line: 2, Column: 1}) || g.Notes.Cut != CutNone || g.Notes.Parsed != 2 {
		t.Fatalf("over the limit: %+v\n%s", g.Notes, dump(&g))
	}

	g = mustBuild(t, &Builder{}, docStmts(padded("big", MaxDocBytes)))
	if !hasTitle(&g, "big") || g.Notes.Unparsed != 0 || g.Notes.Cut != CutNone {
		t.Fatalf("exactly the limit: %+v", g.Notes)
	}
}

// M5: Reset returns while a Build runs, and that build does not store
// its memo.
func TestReviewResetDoesNotWait(t *testing.T) {
	var b Builder

	big := docStmts(genScript(1, 1150)...) // one 1 MB parse
	done := make(chan struct{})

	go func() {
		defer close(done)

		if _, err := b.Build(context.Background(), big); err != nil {
			t.Error(err)
		}
	}()

	for b.build.TryLock() { // wait until the build holds its lock
		b.build.Unlock()
	}

	b.Reset()

	select {
	case <-done:
		t.Fatal("Reset returned only after the build finished")
	default:
	}

	<-done

	if b.memo != nil {
		t.Fatalf("the build stored its memo after Reset: %d statements", len(b.memo))
	}

	if g := mustBuild(t, &b, big); g.Notes.Parsed != 1 {
		t.Fatalf("after Reset, the build parsed %d, want 1", g.Notes.Parsed)
	}

	if g := mustBuild(t, &b, big); g.Notes.Parsed != 0 {
		t.Fatalf("a build without Reset parsed %d, want 0", g.Notes.Parsed)
	}
}

// M4: one statement parses at most MaxLiterals literals; the rest stay
// dynamic boxes. A cancel stops between literal parses.
func TestReviewLiteralBound(t *testing.T) {
	block := func(n int) string {
		return "BEGIN\n" + strings.Repeat("EXECUTE IMMEDIATE 'SELECT 1 FROM t';\n", n) + "END"
	}

	g := mustBuild(t, &Builder{}, docStmts(block(MaxLiterals)))
	if g.Notes.Parsed != 1+MaxLiterals || g.Notes.Dynamic != 0 {
		t.Fatalf("%d literals: %+v", MaxLiterals, g.Notes)
	}

	g = mustBuild(t, &Builder{}, docStmts(block(1000)))
	if g.Notes.Parsed != 1+MaxLiterals || g.Notes.Dynamic != 1000-MaxLiterals || g.Notes.Cut != CutNone {
		t.Fatalf("1,000 literals: %+v", g.Notes)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := parseCtx(ctx, block(3)); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled literal parse: %v", err)
	}
}

// stmtBox is the index of statement n's box, or -1.
func stmtBox(g *Graph, n int32) int {
	for i, nd := range g.Nodes {
		if nd.Kind == KindBox && nd.Stmt == n {
			return i
		}
	}

	return -1
}

// M3: a statement over a cap still draws what fits.
func TestReviewPartialStatements(t *testing.T) {
	union := make([]string, 2100)
	for i := range union {
		union[i] = fmt.Sprintf("SELECT 1 FROM u%d", i)
	}

	var join strings.Builder

	join.WriteString("SELECT 1 FROM j0")

	for i := 1; i < 1000; i++ {
		fmt.Fprintf(&join, " JOIN j%d USING (id)", i)
	}

	cases := []struct {
		name, sql, more string
	}{
		{"2,100-arm UNION", strings.Join(union, " UNION ALL "), "+1800 more tables"},
		{"1,000-table JOIN", join.String(), "+700 more tables"},
		{"1 MB statement of 1,150 CTEs", genStatement(0, 1150), "+2001 more tables"},
	}

	for _, c := range cases {
		g := buildStmts(t, docStmts(c.sql, "SELECT x FROM after_t"))
		if len(g.Nodes) == 0 || stmtBox(&g, 1) < 0 || !hasTitle(&g, c.more) || !hasTitle(&g, "after_t") ||
			g.Notes.Cut != CutNone {
			t.Errorf("%s: %d nodes, notes %+v", c.name, len(g.Nodes), g.Notes)
		}
	}
}

// M3: MaxReadsPerBox reads draw; one more folds into one node.
func TestReviewReadsPerBox(t *testing.T) {
	g := buildSQL(t, wide(MaxReadsPerBox))
	if hasTitle(&g, "+1 more tables") || len(g.Nodes) != MaxReadsPerBox+2 {
		t.Fatalf("%d reads: %d nodes", MaxReadsPerBox, len(g.Nodes))
	}

	g = buildSQL(t, wide(MaxReadsPerBox+1))

	more := nodeIndex(&g, "+1 more tables")
	if more < 0 || len(g.Nodes) != MaxReadsPerBox+3 || !reaches(&g, more, nodeIndex(&g, "<Result>")) {
		t.Fatalf("%d reads:\n%s", MaxReadsPerBox+1, dump(&g))
	}
}

// M3: at the node bound, a statement draws its box, final query and
// result and as many CTEs and reads as fit, in source order, folds the
// rest, and the cut points at the first item left out.
func TestReviewPartialAtBound(t *testing.T) {
	last := "WITH c1 AS (SELECT x FROM p1 JOIN p2 USING (id)), c2 AS (SELECT x FROM p3 JOIN p4 USING (id)) SELECT x FROM c1, c2"
	// 664 inserts take 1,992 nodes, leaving 8. Box, final and result
	// take 3; c1, p1, p2 and c2 take 4; p3 and p4 fold into "+2 more
	// tables": 8. Drawing p3 too would need 9.
	parts := append(inserts(664), last)
	doc := strings.Join(parts, "\n")
	g := buildStmts(t, docStmts(parts...))

	if g.Notes.Cut != CutNodes || g.Notes.CutStmt != 665 || len(g.Nodes) != MaxNodes {
		t.Fatalf("notes %+v, %d nodes", g.Notes, len(g.Nodes))
	}

	nodes := names(&g)
	for _, want := range []string{"665 · SELECT", "665 · SELECT › c1", "665 · SELECT › c2", "665 · SELECT › SELECT", "<Result>", "p1", "p2", "+2 more tables"} {
		if !slices.Contains(nodes, want) {
			t.Errorf("no %q in\n%s", want, dump(&g))
		}
	}

	if want := docPos(t, doc, "p3", 1); g.Notes.CutAt != want {
		t.Errorf("cut at %+v, want the first read left out at %+v", g.Notes.CutAt, want)
	}
}

// M3: a statement that alone crosses a walk bound keeps what was walked
// before the stop.
func TestReviewWalkCutKeepsUnits(t *testing.T) {
	g := buildStmts(t, docStmts("BEGIN IF a THEN SELECT x FROM before_t; END IF; "+nestedSelect(1000)+"; END"))

	if g.Notes.Cut != CutDepth || g.Notes.CutStmt != 1 || !hasTitle(&g, "before_t") {
		t.Fatalf("notes %+v\n%s", g.Notes, dump(&g))
	}
}

// L8: adding a query above others keeps their keys (and their results'
// and CTEs'), unless the new one reads the same thing first.
func TestReviewQueryKeys(t *testing.T) {
	// readerKey is the key of the node table reads into.
	readerKey := func(g *Graph, table string) uint64 {
		if i := nodeIndex(g, table); i >= 0 && len(g.Edges(i)) > 0 {
			return g.Nodes[g.Edges(i)[0]].Key
		}

		return 0
	}

	base := []string{"SELECT x FROM a", "WITH c AS (SELECT x FROM b) SELECT x FROM c"}
	g1 := buildStmts(t, docStmts(base...))
	g2 := buildStmts(t, docStmts(append([]string{"SELECT x FROM z"}, base...)...))

	for _, table := range []string{"a", "b"} {
		if readerKey(&g1, table) != readerKey(&g2, table) {
			t.Errorf("a query added above changed the key of the node reading %s", table)
		}
	}

	if g1.Nodes[stmtBox(&g1, 2)].Key != g2.Nodes[stmtBox(&g2, 3)].Key {
		t.Error("a query added above changed the key of the WITH query's box")
	}

	// The same first read: the boxes are told apart by order only.
	g3 := buildStmts(t, docStmts(append([]string{"SELECT y FROM a"}, base...)...))
	if g3.Nodes[stmtBox(&g3, 2)].Key == g1.Nodes[stmtBox(&g1, 1)].Key {
		t.Error("two queries reading a first: the second kept the first's key")
	}
}
