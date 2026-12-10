package lineage

import (
	"slices"
	"testing"
)

func TestFromRangeVisibility(t *testing.T) {
	const (
		derived = " CROSS JOIN (SELECT id FROM beta.items) AS item"
		withCTE = "WITH c AS (SELECT id FROM source_data.rows) "
		fromCTE = "FROM seed_data.rows AS s CROSS JOIN (SELECT id FROM c) AS t"
		array   = "FROM alpha.rows AS a CROSS JOIN "
		parts   = " CROSS JOIN parts.items"
	)

	cases := []struct {
		name, sql string
		sources   []string
	}{
		{"derived table with sibling alias", "FROM alpha.rows AS beta" + derived, []string{"alpha.rows", "beta.items"}},
		{"derived table with renamed sibling", "FROM alpha.rows AS a" + derived, []string{"alpha.rows", "beta.items"}},
		{
			"derived table uses outer range", "SELECT (SELECT COUNT(*) FROM inner_data.rows AS b " +
				"CROSS JOIN (SELECT id FROM o.items) AS t) FROM outer_data.rows AS o",
			[]string{"outer_data.rows", "inner_data.rows"},
		},
		{"derived table sees CTE", withCTE + "SELECT t.id " + fromCTE, []string{"source_data.rows", "seed_data.rows"}},
		{"standalone FROM sees CTE", withCTE + fromCTE, []string{"source_data.rows", "seed_data.rows"}},
		{"unnamed UNNEST", array + "UNNEST(a.payload.parts)" + parts, []string{"alpha.rows", "parts.items"}},
		{"renamed UNNEST", array + "UNNEST(a.payload.parts) AS part" + parts, []string{"alpha.rows", "parts.items"}},
		{"named UNNEST", array + "UNNEST(a.payload.parts) AS parts" + parts, []string{"alpha.rows"}},
		{"bare array path", array + "a.payload.parts" + parts, []string{"alpha.rows"}},
		{"UNNEST subquery", array + "UNNEST(ARRAY(SELECT id FROM beta.items))", []string{"alpha.rows", "beta.items"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := buildSQL(t, tc.sql)
			if g.Notes.Unparsed != 0 || g.Notes.Parsed != 1 || g.Notes.Cut != CutNone {
				t.Fatalf("unexpected parse notes %+v", g.Notes)
			}

			result := nodeIndex(&g, "<Result>")
			for _, source := range tc.sources {
				if !reaches(&g, nodeIndex(&g, source), result) {
					t.Errorf("%s does not reach the result\n%s", source, dump(&g))
				}
			}

			for i, n := range g.Nodes {
				if n.Kind == KindTable && !slices.Contains(tc.sources, g.Title(i)) {
					t.Errorf("unexpected table %s\n%s", g.Title(i), dump(&g))
				}
			}
		})
	}
}
