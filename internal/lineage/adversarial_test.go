package lineage

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/workload"
)

func TestUnterminated(t *testing.T) {
	for _, bad := range []string{
		"SELECT x FROM t WHERE x = 'abc",
		"SELECT x FROM t /* open comment",
		"WITH a AS (SELECT 1",
		"SELECT x FROM {{ ref('t') }}",
	} {
		g := buildStmts(t, docStmts("SELECT x FROM before_t", bad, "SELECT x FROM after_t"))

		nodes := names(&g)
		if g.Notes.Unparsed != 1 || g.Notes.FirstUnparsed != (Pos{Line: 2, Column: 1}) ||
			!slices.Contains(nodes, "before_t") || !slices.Contains(nodes, "after_t") {
			t.Errorf("%q: %+v\n%s", bad, g.Notes, dump(&g))
		}
	}
}

func TestDeepControlFlow(t *testing.T) {
	ifs := func(n int) string {
		return strings.Repeat("IF a THEN ", n) + "SELECT x FROM deep;" + strings.Repeat(" END IF;", n)
	}

	g := buildStmts(t, docStmts(ifs(10)))
	if g.Notes.Cut != CutNone || len(g.Frames) != 2*MaxFrameDepth || g.Frames[len(g.Frames)-2].Flags&FrameCut == 0 {
		t.Fatalf("10 nested IFs:\n%s", dump(&g))
	}

	if sub := buildStmts(t, docStmts(nestedSelect(150))); sub.Notes.Cut != CutNone {
		t.Fatalf("150 nested subqueries: cut %v", sub.Notes.Cut)
	}

	g = buildStmts(t, docStmts("SELECT x FROM first_t", ifs(5000)))
	if g.Notes.Cut != CutDepth || g.Notes.CutStmt != 2 || !slices.Contains(names(&g), "first_t") {
		t.Fatalf("5,000 nested IFs: %+v", g.Notes)
	}
}

func TestCaseOnlyNames(t *testing.T) {
	g := buildSQL(t, `CREATE TEMP TABLE Stage AS SELECT 1 AS x;
CREATE TEMP TABLE stage AS SELECT 2 AS x;
SELECT x FROM prod.Users;
SELECT x FROM prod.users;
WITH Daily AS (SELECT 1 AS x) SELECT x FROM daily`)

	nodes := names(&g)
	for _, want := range []string{"temp Stage", "temp stage", "prod.Users", "prod.users", "5 · SELECT › Daily"} {
		if !slices.Contains(nodes, want) {
			t.Errorf("no node %q in\n%s", want, dump(&g))
		}
	}
}

// TestShapesInsideBlocks reruns name cases inside an IF and a WHILE:
// the same tables appear, and the boxes sit in the frames.
func TestShapesInsideBlocks(t *testing.T) {
	shapes := []string{
		"WITH RECURSIVE r AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM r WHERE n < 3) SELECT n FROM r",
		"SELECT (SELECT COUNT(*) FROM o.items) AS n FROM orders o",
		"FROM t |> JOIN u USING (id) |> WHERE x IN (SELECT y FROM v)",
		"SELECT x FROM `proj.ds.events_*`",
		"SELECT x FROM `region-us`.INFORMATION_SCHEMA.JOBS",
	}

	flat := buildSQL(t, strings.Join(shapes, ";\n"))

	for _, wrap := range []string{"IF c THEN %s; END IF", "WHILE c DO %s; END WHILE"} {
		inner := strings.Join(shapes, "; ")
		g := buildStmts(t, docStmts(strings.Replace(wrap, "%s", inner, 1)))

		for i, n := range flat.Nodes {
			if n.Kind != KindTable {
				continue
			}

			if !slices.Contains(names(&g), flat.Title(i)) {
				t.Errorf("%s: no table %s", wrap, flat.Title(i))
			}
		}

		for _, n := range g.Nodes {
			if n.Kind == KindBox && n.Frame < 0 {
				t.Errorf("%s: a box at the top level\n%s", wrap, dump(&g))
			}
		}
	}
}

// TestWorkloadBig: 3,000 one-line statements stop at the node bound, at
// the statement the cost estimate predicts.
func TestWorkloadBig(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(workload.Big()), "\n")
	g := buildStmts(t, docStmts(lines...))

	// The first 50 statements add 3 nodes (a new table, the box, the
	// result), the rest reuse a table and add 2.
	nodes, want := 0, int32(0)

	for i := range lines {
		cost := 2
		if i < 50 {
			cost++
		}

		if nodes+cost > MaxNodes {
			want = int32(i + 1)

			break
		}

		nodes += cost
	}

	if g.Notes.Cut != CutNodes || g.Notes.CutStmt != want || len(g.Nodes) != nodes {
		t.Fatalf("cut %v at %d with %d nodes, want at %d with %d", g.Notes.Cut, g.Notes.CutStmt, len(g.Nodes), want, nodes)
	}
}

func TestManySetStatements(t *testing.T) {
	parts := make([]string, 10_001)
	for i := range 10_000 {
		parts[i] = "SET i = i + 1"
	}

	parts[10_000] = "SELECT x FROM t"

	var b Builder

	g := mustBuild(t, &b, docStmts(parts...))
	if g.Notes.Parsed != 1 || g.Title(1) != "10001 · SELECT" {
		t.Fatalf("parsed %d\n%s", g.Notes.Parsed, dump(&g))
	}
}

func FuzzBuild(f *testing.F) {
	for _, s := range []string{
		"SELECT x FROM a JOIN b USING (id)",
		"CREATE TEMP TABLE t AS SELECT x FROM s; CREATE OR REPLACE TEMP TABLE t AS SELECT x FROM t; SELECT x FROM t",
		"WITH RECURSIVE r AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM r) SELECT n FROM r",
		"IF c THEN CREATE TEMP TABLE t AS SELECT 1 AS x; CREATE TEMP TABLE u AS SELECT x FROM t; ELSE CREATE TEMP TABLE u AS SELECT 2 AS x; CREATE TEMP TABLE t AS SELECT x FROM u; END IF; SELECT x FROM t",
		"WHILE TRUE DO INSERT INTO agg SELECT x FROM agg; END WHILE",
		"EXECUTE IMMEDIATE 'EXECUTE IMMEDIATE \\'SELECT 1 FROM inner_t\\''",
		"CALL p.x(); SELECT x FROM t",
		"FROM t |> WITH w AS (FROM ww) |> JOIN w USING (id) |> INSERT INTO dst",
		"BEGIN SELECT 1; EXCEPTION WHEN ERROR THEN SELECT 2; END",
		"SELECT x FROM t WHERE x = 'abc",
		"MERGE t USING s ON FALSE WHEN NOT MATCHED THEN INSERT ROW",
	} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, sql string) {
		if len(sql) > 1<<16 {
			return
		}

		var parts []string

		for p := range strings.SplitSeq(sql, ";") {
			if strings.TrimSpace(p) != "" {
				parts = append(parts, p)
			}
		}

		var b Builder

		g := mustBuild(t, &b, docStmts(parts...))
		if again := mustBuild(t, &b, docStmts(parts...)); dump(&again) != dump(&g) {
			t.Fatal("a warm rebuild gave another graph")
		}

		checkBatched(t, docStmts(parts...))
	})
}
