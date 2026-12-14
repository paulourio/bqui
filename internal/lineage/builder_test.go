package lineage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

// docA has 12 statements: 10 to parse, 2 the prefilter skips.
func docA() []string {
	return []string{
		"CREATE TEMP TABLE s AS SELECT x FROM src.a",
		"SET i = 0",
		"INSERT INTO agg SELECT x FROM s",
		"SELECT x FROM agg WHERE x > 1",
		"UPDATE agg SET x = 2 WHERE TRUE",
		"DECLARE d INT64 DEFAULT 0",
		"WITH c AS (SELECT x FROM s) SELECT x FROM c",
		"MERGE agg USING src.b ON FALSE WHEN NOT MATCHED THEN INSERT ROW",
		"DELETE FROM agg WHERE x IN (SELECT x FROM src.c)",
		"CREATE TABLE out.t AS SELECT x FROM agg",
		"IF i > 0 THEN SELECT x FROM out.t; END IF",
		"SELECT x FROM s",
	}
}

func docB() []string {
	return []string{"SELECT y FROM other.one", "SELECT y FROM other.two", "SET j = 1"}
}

func mustBuild(t *testing.T, b *Builder, stmts []lsp.StatementInfo) Graph {
	t.Helper()

	g, err := b.Build(context.Background(), stmts)
	if err != nil {
		t.Fatal(err)
	}

	checkInvariants(t, &g)

	return g
}

func keySet(g *Graph) map[uint64]string {
	nodes := names(g)
	out := make(map[uint64]string, len(g.Nodes))

	for i, n := range g.Nodes {
		out[n.Key] = nodes[i]
	}

	return out
}

func TestMemo(t *testing.T) {
	var b Builder

	a := docStmts(docA()...)

	g1 := mustBuild(t, &b, a)
	if g1.Notes.Parsed != 10 {
		t.Fatalf("first build parsed %d, want 10", g1.Notes.Parsed)
	}

	g2 := mustBuild(t, &b, a)
	if g2.Notes.Parsed != 0 || dump(&g2) != dump(&g1) {
		t.Fatalf("rebuild parsed %d; same graph %v", g2.Notes.Parsed, dump(&g2) == dump(&g1))
	}

	for i := range g1.Nodes {
		if g1.Nodes[i] != g2.Nodes[i] {
			t.Fatalf("node %d differs on rebuild", i)
		}
	}

	// Edit statement 5: one parse, and only its box and the version it
	// writes (and the versions after it) change keys.
	edited := docA()
	edited[4] = "UPDATE agg SET x = 3 WHERE x IN (SELECT x FROM src.extra)"

	g3 := mustBuild(t, &b, docStmts(edited...))
	if g3.Notes.Parsed != 1 {
		t.Fatalf("edit parsed %d, want 1", g3.Notes.Parsed)
	}

	k1, k3 := keySet(&g1), keySet(&g3)
	for k, name := range k1 {
		if _, ok := k3[k]; !ok {
			t.Errorf("edit changed the key of %s", name)
		}
	}

	if len(k3) != len(k1)+1 {
		t.Errorf("edit: %d keys, want %d (src.extra added)", len(k3), len(k1)+1)
	}

	// Three blank lines at the top: same texts, so no parse, and every
	// position moves down 3 lines.
	shifted := docStmts(edited...)
	for i := range shifted {
		shifted[i].Range.Start.Line += 3
	}

	g4 := mustBuild(t, &b, shifted)
	if g4.Notes.Parsed != 0 {
		t.Fatalf("moved statements parsed %d", g4.Notes.Parsed)
	}

	for i := range g4.Nodes {
		if g4.Nodes[i].Line != g3.Nodes[i].Line+3 || g4.Nodes[i].Column != g3.Nodes[i].Column {
			t.Fatalf("node %d at %d:%d, was %d:%d", i, g4.Nodes[i].Line, g4.Nodes[i].Column, g3.Nodes[i].Line, g3.Nodes[i].Column)
		}
	}

	// A disjoint document replaces the memo; going back parses A again.
	mustBuild(t, &b, docStmts(docB()...))

	// Its SET is remembered too: its variables, read without a parse.
	if len(b.memo) != 3 {
		t.Fatalf("memo holds %d statements after document B, want 3", len(b.memo))
	}

	if g := mustBuild(t, &b, a); g.Notes.Parsed != 10 {
		t.Fatalf("back to A parsed %d, want 10", g.Notes.Parsed)
	}
}

func TestMemoLiteralsAndFailures(t *testing.T) {
	cases := []struct {
		name     string
		sql      string
		parsed   int
		unparsed int
	}{
		{"literal", "EXECUTE IMMEDIATE 'SELECT x FROM t'", 2, 0},
		{"broken", "SELECT x FROM t WHERE x = 'abc", 1, 1},
	}

	for _, c := range cases {
		var b Builder

		stmts := docStmts(c.sql)

		miss := mustBuild(t, &b, stmts)
		hit := mustBuild(t, &b, stmts)

		if miss.Notes.Parsed != c.parsed || hit.Notes.Parsed != 0 ||
			miss.Notes.Unparsed != c.unparsed || hit.Notes.Unparsed != c.unparsed {
			t.Errorf("%s: miss %+v, hit %+v", c.name, miss.Notes, hit.Notes)
		}
	}
}

func TestMemoSharedText(t *testing.T) {
	var b Builder

	g := mustBuild(t, &b, docStmts("INSERT INTO a SELECT x FROM s", "INSERT INTO a SELECT x FROM s"))
	if g.Notes.Parsed != 1 {
		t.Fatalf("two equal statements parsed %d times", g.Notes.Parsed)
	}

	boxes := 0

	for _, n := range g.Nodes {
		if n.Kind == KindBox {
			boxes++
		}
	}

	if boxes != 2 {
		t.Fatalf("%d boxes, want 2", boxes)
	}
}

func TestCancel(t *testing.T) {
	var b Builder

	a := docStmts(docA()...)
	mustBuild(t, &b, a)

	before := len(b.memo)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := b.Build(ctx, docStmts(docB()...)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled build: %v", err)
	}

	if len(b.memo) != before {
		t.Fatalf("cancel changed the memo: %d, was %d", len(b.memo), before)
	}

	if g := mustBuild(t, &b, a); g.Notes.Parsed != 0 {
		t.Fatalf("after cancel, A parsed %d", g.Notes.Parsed)
	}

	b.Reset()

	if g := mustBuild(t, &b, a); g.Notes.Parsed != 10 {
		t.Fatalf("after Reset, A parsed %d", g.Notes.Parsed)
	}
}

// TestConcurrentBuilds: builds on one Builder from several goroutines
// give the graphs sequential builds give. Run with -race.
func TestConcurrentBuilds(t *testing.T) {
	docs := [][]lsp.StatementInfo{docStmts(docA()...), docStmts(docB()...)}

	var seq Builder

	want := make([]string, len(docs))
	for i, d := range docs {
		g := mustBuild(t, &seq, d)
		want[i] = dump(&g)
	}

	var (
		b    Builder
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []string
	)

	for w := range 4 {
		wg.Go(func() {
			for i := range 20 {
				d := (w + i) % 2

				g, err := b.Build(context.Background(), docs[d])
				if err == nil && dump(&g) == want[d] {
					continue
				}

				mu.Lock()
				errs = append(errs, fmt.Sprintf("worker %d build %d: %v", w, i, err))
				mu.Unlock()
			}
		})
	}

	wg.Wait()

	if len(errs) > 0 {
		t.Fatal(strings.Join(errs, "\n"))
	}
}

// TestWalkBoundAcrossStatements: the walk bound counts every statement's
// visits, remembered or not, so a warm rebuild cuts where a cold one did.
func TestWalkBoundAcrossStatements(t *testing.T) {
	// Dense statements: many nodes per byte, so the walk bound comes
	// long before the document bound.
	stmt := func(i int) string {
		return fmt.Sprintf("SELECT %d, ", i) + strings.TrimSuffix(strings.Repeat("(SELECT 1 FROM t),", 200), ",")
	}

	w := parse(stmt(0)).walked
	k := MaxWalkNodes / w

	texts := make([]string, k+1)
	for i := range texts {
		texts[i] = stmt(i)
	}

	var b Builder

	under := mustBuild(t, &b, docStmts(texts[:k]...))
	if under.Notes.Cut != CutNone {
		t.Fatalf("%d statements of %d nodes: cut %v", k, w, under.Notes.Cut)
	}

	cold := mustBuild(t, &Builder{}, docStmts(texts...))
	warm := mustBuild(t, &b, docStmts(texts...))

	for _, g := range []Graph{cold, warm} {
		if g.Notes.Cut != CutWalk || g.Notes.CutStmt != int32(k+1) {
			t.Fatalf("%d statements: %+v", k+1, g.Notes)
		}
	}

	if warm.Notes.Parsed != 1 || dump(&warm) != dump(&cold) {
		t.Fatalf("warm build parsed %d; same graph %v", warm.Notes.Parsed, dump(&warm) == dump(&cold))
	}
}

func TestKeysAcrossEdits(t *testing.T) {
	base := []string{
		"CREATE TEMP TABLE s AS SELECT x FROM src",
		"INSERT INTO agg SELECT x FROM s",
		"WITH c1 AS (SELECT x FROM s), c2 AS (SELECT x FROM c1) SELECT x FROM c2",
		"WHILE TRUE DO SELECT x FROM agg; END WHILE",
	}
	g0 := buildStmts(t, docStmts(base...))
	k0 := keySet(&g0)

	subset := func(name string, g *Graph, skip func(string) bool) {
		k := keySet(g)
		for key, n := range k0 {
			if _, ok := k[key]; !ok && !skip(n) {
				t.Errorf("%s changed the key of %s", name, n)
			}
		}
	}
	none := func(string) bool { return false }

	other := buildStmts(t, docStmts(append([]string{"INSERT INTO other SELECT 1"}, base...)...))
	subset("an INSERT INTO other at the top", &other, none)

	sel := buildStmts(t, docStmts(append([]string{"SELECT 1"}, base...)...))
	subset("a SELECT at the top", &sel, func(n string) bool {
		return strings.Contains(n, "SELECT") || strings.HasPrefix(n, "<Result")
	})

	renamed := append([]string(nil), base...)
	renamed[2] = "WITH c1 AS (SELECT x FROM s), c3 AS (SELECT x FROM c1) SELECT x FROM c3"
	rg := buildStmts(t, docStmts(renamed...))
	subset("renaming one CTE", &rg, func(n string) bool { return strings.HasSuffix(n, "› c2") })

	if len(keySet(&rg)) != len(k0) {
		t.Errorf("renaming one CTE changed the node count")
	}

	if g0.Frames[0].Key != rg.Frames[0].Key || g0.Frames[0].Key != other.Frames[0].Key {
		t.Error("an edit outside the WHILE changed its frame key")
	}
}

// TestDropTableEndsTempTable: after DROP TABLE stage, a read of stage is the permanent table,
// not the dropped temp table.
func TestDropTableEndsTempTable(t *testing.T) {
	g := buildSQL(t, "CREATE TEMP TABLE stage AS SELECT id FROM raw_input;\n"+
		"DROP TABLE stage;\n"+
		"SELECT id FROM stage;")
	d := dump(&g)
	if strings.Contains(d, "temp stage -> 3 · SELECT") {
		t.Fatalf("DROP TABLE stage did not expire temp stage; post-DROP SELECT linked to dropped temp table instead of permanent table stage:\n%s", d)
	}
}
