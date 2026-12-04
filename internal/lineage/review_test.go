package lineage

import (
	"slices"
	"testing"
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
