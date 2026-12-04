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
