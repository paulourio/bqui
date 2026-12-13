package sqlorder

import (
	"errors"
	"testing"
)

// TestPlanByPositionKeys: a column named by its position replaces the
// ORDER BY key at that position (and only it), an f0_ reached through *
// from a subquery is named by position, and a value table is refused
// rather than ordered by a position it does not have.
func TestPlanByPositionKeys(t *testing.T) {
	a := newTestAnalyzer(t)

	cases := []struct {
		name, sql string
		path      []string
		ordinal   int
		desc      bool
		want      string // "" expects a refusal
	}{
		{"f0_ through * of a subquery", "SELECT * FROM (SELECT a, a + 1 FROM t)", p("f0_"), 2, true, "SELECT * FROM (SELECT a, a + 1 FROM t) ORDER BY 2 DESC"},
		{"f0_ through * of a CTE", "WITH c AS (SELECT a, a + 1 FROM t) SELECT * FROM c", p("f0_"), 2, true, "WITH c AS (SELECT a, a + 1 FROM t) SELECT * FROM c ORDER BY 2 DESC"},
		{"f0_ through * without position", "SELECT * FROM (SELECT a, a + 1 FROM t)", p("f0_"), 0, true, ""},
		{"positional key replaced, not repeated", "SELECT a, a + 1 FROM t ORDER BY 2 DESC", p("f0_"), 2, false, "SELECT a, a + 1 FROM t ORDER BY 2"},
		{"other key of a repeated name kept", "SELECT a AS x, b AS x FROM t ORDER BY 1", p("x"), 2, true, "SELECT a AS x, b AS x FROM t ORDER BY 2 DESC, 1"},
		{"aggregate keys of a repeated name", "FROM t |> AGGREGATE COUNT(*) AS n GROUP AND ORDER BY a, b AS a", p("a"), 2, true, ""},
		{"value table", "SELECT AS VALUE STRUCT(a AS x, b AS y) FROM t", p("x"), 1, true, ""},
		{"control: unique name keeps its key", "SELECT a, b FROM t ORDER BY 2, 1", p("b"), 2, true, "SELECT a, b FROM t ORDER BY b DESC, 1"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			edits, err := PlanAtOrdinal(c.sql, "", c.path, c.ordinal, c.desc)
			if c.want == "" {
				if _, ok := errors.AsType[*RefusalError](err); !ok {
					t.Fatalf("err = %v (edit %q), want a refusal", err, Apply(c.sql, edits))
				}

				return
			}

			if err != nil {
				t.Fatalf("refused: %v", err)
			}

			got := Apply(c.sql, edits)
			if got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}

			if err := a.analyze(got); err != nil {
				t.Errorf("edited SQL does not analyze: %v", err)
			}
		})
	}
}

// TestInferOrderByOutOfScope: after the derived column's pipe steps only
// the query's output columns are in scope, so an order on a range
// variable of a parenthesized join, an UNNEST alias or a column the
// SELECT does not project is not inferred; one on output columns,
// with functions and date parts, or after a * is (controls).
func TestInferOrderByOutOfScope(t *testing.T) {
	for _, c := range []struct{ sql, want string }{
		{"SELECT a.id FROM (a JOIN b ON a.k = b.k) ORDER BY a.k + 1", ""},
		{"SELECT id FROM t, UNNEST([1]) AS u ORDER BY u + 1", ""},
		{"SELECT id FROM t ORDER BY a + 1", ""},
		{"SELECT id, created_at FROM orders ORDER BY DATE_TRUNC(created_at, MONTH) DESC", "DATE_TRUNC(created_at, MONTH) DESC"},
		{"SELECT id, total FROM orders ORDER BY CAST(total AS STRING)", "CAST(total AS STRING)"},
		{"SELECT * FROM orders ORDER BY total + 1", "total + 1"},
		// WEEK(MONDAY) names a date part, and names an expression declares
		// (a subquery's UNNEST alias, a lambda's argument) are in scope
		// inside it.
		{"SELECT id, created_at FROM orders ORDER BY DATE_TRUNC(DATE(created_at), WEEK(MONDAY))", "DATE_TRUNC(DATE(created_at), WEEK(MONDAY))"},
		{"SELECT id, arr FROM t ORDER BY ARRAY_LENGTH(ARRAY(SELECT e FROM UNNEST(arr) AS e))", "ARRAY_LENGTH(ARRAY(SELECT e FROM UNNEST(arr) AS e))"},
		{"SELECT id, arr FROM t ORDER BY ARRAY_LENGTH(ARRAY_FILTER(arr, e -> e > 0))", "ARRAY_LENGTH(ARRAY_FILTER(arr, e -> e > 0))"},
		{"SELECT id, arr FROM t ORDER BY ARRAY_LENGTH(ARRAY_FILTER(arr, (e, i) -> e > i))", "ARRAY_LENGTH(ARRAY_FILTER(arr, (e, i) -> e > i))"},
		// Controls: an out-of-scope name inside them is still caught.
		{"SELECT o.id, o.arr FROM orders AS o ORDER BY ARRAY_LENGTH(ARRAY(SELECT e FROM UNNEST(o.arr) AS e))", ""},
		{"SELECT id, arr FROM t ORDER BY ARRAY_LENGTH(ARRAY_FILTER(arr, e -> e > a))", ""},
	} {
		if got := InferOrderBy(c.sql, nil); got != c.want {
			t.Errorf("InferOrderBy(%q) = %q, want %q", c.sql, got, c.want)
		}
	}
}
