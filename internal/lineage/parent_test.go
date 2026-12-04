package lineage

import "testing"

// A merge before a box (the IF branches' writes of src fold into one
// version) renumbers the nodes after it; the box's CTEs must still name
// their box as Parent.
func TestParentAfterMerge(t *testing.T) {
	g := buildStmts(t, docStmts(
		"IF ok THEN\n  CREATE TEMP TABLE src AS SELECT id FROM p.a;\nELSE\n  CREATE TEMP TABLE src AS SELECT id FROM p.b;\nEND IF;",
		"WITH daily AS (SELECT id FROM src) SELECT id FROM daily;",
	))

	for i, n := range g.Nodes {
		if n.Kind == KindCTE && g.Title(int(n.Parent)) != "4 · SELECT" {
			t.Errorf("CTE %d (%s) has parent %d (%s)\n%s", i, g.Title(i), n.Parent, g.Title(int(n.Parent)), dump(&g))
		}
	}
}
