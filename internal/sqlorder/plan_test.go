package sqlorder

import (
	"errors"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/sqlast"
)

func p(parts ...string) []string { return parts }

// TestPlan is the golden table of sort edits: the clicked column is total,
// descending, unless stated.
func TestPlan(t *testing.T) {
	total := p("total")

	cases := []struct {
		name, before string
		path         []string
		desc         bool
		after        string
	}{
		{"3 insert", "SELECT id, total FROM t", total, true, "SELECT id, total FROM t ORDER BY total DESC"},
		{"3 ascending is the default", "SELECT id, total FROM t", total, false, "SELECT id, total FROM t ORDER BY total"},
		{"3 prepend", "SELECT id, total FROM t ORDER BY id", total, true, "SELECT id, total FROM t ORDER BY total DESC, id"},
		{"3 move", "SELECT id, total FROM t ORDER BY id DESC, total ASC", total, true, "SELECT id, total FROM t ORDER BY total DESC, id DESC"},
		{"3 direction", "SELECT id, total FROM t ORDER BY total DESC", total, false, "SELECT id, total FROM t ORDER BY total"},
		{"3 alias", "SELECT id, total AS amt FROM t ORDER BY id", p("amt"), true, "SELECT id, total AS amt FROM t ORDER BY amt DESC, id"},
		{
			"3 other keys byte for byte", "SELECT id, total FROM t ORDER BY id  NULLS FIRST, total + 1", total, true,
			"SELECT id, total FROM t ORDER BY total DESC, id  NULLS FIRST, total + 1",
		},
		{"4 limit", "SELECT id, total FROM t LIMIT 10", total, true, "SELECT id, total FROM t LIMIT 10 |> ORDER BY total DESC"},
		{"4 top-N kept", "SELECT id, total FROM t ORDER BY id LIMIT 10", total, true, "SELECT id, total FROM t ORDER BY id LIMIT 10 |> ORDER BY total DESC"},
		{"4 multi-line", "SELECT id, total\n  FROM t\n LIMIT 10", total, true, "SELECT id, total\n  FROM t\n LIMIT 10\n|> ORDER BY total DESC"},
		{"2 append", "FROM t |> WHERE x > 0", total, true, "FROM t |> WHERE x > 0 |> ORDER BY total DESC"},
		{"2 FROM alone", "FROM t", total, true, "FROM t |> ORDER BY total DESC"},
		{"2 after a pipe LIMIT", "FROM t |> ORDER BY id |> LIMIT 5", total, true, "FROM t |> ORDER BY id |> LIMIT 5 |> ORDER BY total DESC"},
		{"1 rewrite", "FROM t |> ORDER BY id", total, true, "FROM t |> ORDER BY total DESC, id"},
		{"1 move", "FROM t |> ORDER BY id, total", total, true, "FROM t |> ORDER BY total DESC, id"},
		{
			"1 after 4", "SELECT id, total FROM t LIMIT 10 |> ORDER BY total DESC", p("id"), false,
			"SELECT id, total FROM t LIMIT 10 |> ORDER BY id, total DESC",
		},
		{
			"5 group and order", "FROM t |> AGGREGATE SUM(v) AS s GROUP AND ORDER BY k", p("s"), true,
			"FROM t |> AGGREGATE SUM(v) AS s GROUP BY k |> ORDER BY s DESC, k",
		},
		{
			"5 suffixes", "FROM t |> AGGREGATE SUM(v) AS s DESC GROUP BY k ASC, j", p("j"), true,
			"FROM t |> AGGREGATE SUM(v) AS s GROUP BY k, j |> ORDER BY j DESC, k ASC, s DESC",
		},
		{
			"5 clicked key moves first", "FROM t |> AGGREGATE COUNT(*) AS n GROUP AND ORDER BY k DESC", p("k"), false,
			"FROM t |> AGGREGATE COUNT(*) AS n GROUP BY k |> ORDER BY k",
		},
		{
			"5 comment with by", "FROM t |> AGGREGATE SUM(v) AS s GROUP /* by key */ AND ORDER BY k", p("s"), true,
			"FROM t |> AGGREGATE SUM(v) AS s GROUP /* by key */ BY k |> ORDER BY s DESC, k",
		},
		{
			"5 line comment with and", "FROM t\n|> AGGREGATE SUM(v) AS s\n   GROUP -- and\n AND ORDER BY k", p("s"), true,
			"FROM t\n|> AGGREGATE SUM(v) AS s\n   GROUP -- and\n BY k\n|> ORDER BY s DESC, k",
		},
		{
			"5 comment with dotless i", "FROM t |> AGGREGATE SUM(v) AS s GROUP /* ııı */ AND ORDER BY k", p("s"), true,
			"FROM t |> AGGREGATE SUM(v) AS s GROUP /* ııı */ BY k |> ORDER BY s DESC, k",
		},
		{
			"5 lower case", "from t |> aggregate sum(v) as s group and order by k", p("s"), true,
			"from t |> aggregate sum(v) as s group by k |> order by s desc, k",
		},
		{
			"5 keeps NULLS", "FROM t |> AGGREGATE SUM(v) AS s GROUP BY k ASC NULLS LAST", p("s"), true,
			"FROM t |> AGGREGATE SUM(v) AS s GROUP BY k |> ORDER BY s DESC, k ASC NULLS LAST",
		},
		{
			"3 keeps COLLATE when turned around", "SELECT id, k FROM t ORDER BY k COLLATE 'und:ci' ASC", p("k"), true,
			"SELECT id, k FROM t ORDER BY k COLLATE 'und:ci' DESC",
		},
		{
			"3 drops the clicked key's NULLS", "SELECT id, k FROM t ORDER BY k NULLS LAST, id", p("k"), true,
			"SELECT id, k FROM t ORDER BY k DESC, id",
		},
		{
			"5 control: no ordering", "FROM t |> AGGREGATE SUM(v) AS s GROUP BY k", p("s"), true,
			"FROM t |> AGGREGATE SUM(v) AS s GROUP BY k |> ORDER BY s DESC",
		},
		{"struct leaf", "SELECT s, total FROM t", p("s", "f"), true, "SELECT s, total FROM t ORDER BY s.f DESC"},
		{
			"table-qualified key", "SELECT o.id, o.total FROM orders AS o ORDER BY o.total DESC, o.id", total, false,
			"SELECT o.id, o.total FROM orders AS o ORDER BY total, o.id",
		},
		{
			"table name as qualifier", "SELECT orders.total FROM orders ORDER BY orders.total", total, true,
			"SELECT orders.total FROM orders ORDER BY total DESC",
		},
		{"quoting", "SELECT `my col`, total FROM t", p("my col"), true, "SELECT `my col`, total FROM t ORDER BY `my col` DESC"},
		{"reserved word", "SELECT `order`, total FROM t", p("order"), true, "SELECT `order`, total FROM t ORDER BY `order` DESC"},
		{
			"escaped name", "SELECT `\\u0074otal` FROM t ORDER BY `\\u0074otal`, id", total, true,
			"SELECT `\\u0074otal` FROM t ORDER BY total DESC, id",
		},
		{"line break in a name", "SELECT `a\\nb` FROM t", p("a\nb"), true, "SELECT `a\\nb` FROM t ORDER BY `a\\nb` DESC"},
		{
			"SET (a, b) is not control flow", "DECLARE a, b INT64;\nSET (a, b) = (1, 2);\nSELECT a AS total", total, true,
			"DECLARE a, b INT64;\nSET (a, b) = (1, 2);\nSELECT a AS total |> ORDER BY total DESC",
		},
		{"keyword case", "select id, total from t", total, true, "select id, total from t order by total desc"},
		{"before ; and comment", "SELECT id, total FROM t; -- done", total, true, "SELECT id, total FROM t ORDER BY total DESC; -- done"},
		{
			"WITH", "WITH a AS (SELECT * FROM t) SELECT id, total FROM a", total, true,
			"WITH a AS (SELECT * FROM t) SELECT id, total FROM a ORDER BY total DESC",
		},
		{"SELECT *", "SELECT * FROM t", total, true, "SELECT * FROM t ORDER BY total DESC"},
		{
			"script without control flow", "CREATE TEMP TABLE x AS SELECT 1 y;\nSELECT id, total FROM t", total, true,
			"CREATE TEMP TABLE x AS SELECT 1 y;\nSELECT id, total FROM t ORDER BY total DESC",
		},
		{
			"DECLARE is not control flow", "DECLARE n INT64 DEFAULT 1;\nSELECT n AS total", total, true,
			"DECLARE n INT64 DEFAULT 1;\nSELECT n AS total |> ORDER BY total DESC",
		},
		{
			"indented multi-line", "  SELECT id,\n         total\n    FROM t", total, true,
			"  SELECT id,\n         total\n    FROM t\n  ORDER BY total DESC",
		},
		{"3 ordinal single match", "SELECT id, total FROM t ORDER BY 2", total, true, "SELECT id, total FROM t ORDER BY total DESC"},
		{"3 ordinal pair match second", "SELECT id, total FROM t ORDER BY 1, 2", total, true, "SELECT id, total FROM t ORDER BY total DESC, 1"},
		{"3 ordinal pair match first", "SELECT id, total FROM t ORDER BY 1 DESC, 2 ASC", p("id"), false, "SELECT id, total FROM t ORDER BY id, 2 ASC"},
		{"3 ordinal prepend", "SELECT id, total FROM t ORDER BY 1", total, true, "SELECT id, total FROM t ORDER BY total DESC, 1"},
		{
			"3 ordinal with group by", "SELECT id, total FROM t GROUP BY 1, 2 ORDER BY 1, 2", total, true,
			"SELECT id, total FROM t GROUP BY 1, 2 ORDER BY total DESC, 1",
		},
		{
			"3 ordinal keeps COLLATE", "SELECT id, total FROM t ORDER BY 2 COLLATE 'und:ci' ASC, 1", total, true,
			"SELECT id, total FROM t ORDER BY total COLLATE 'und:ci' DESC, 1",
		},
		{
			"3 ordinal drops clicked NULLS", "SELECT id, total FROM t ORDER BY 2 NULLS LAST, 1", total, true,
			"SELECT id, total FROM t ORDER BY total DESC, 1",
		},
		{
			"3 ordinal after unnamed expr", "SELECT COUNT(*), total FROM t GROUP BY total ORDER BY 1, 2", total, true,
			"SELECT COUNT(*), total FROM t GROUP BY total ORDER BY total DESC, 1",
		},
		{
			"3 ordinal before star", "SELECT total, * FROM t ORDER BY 1", total, true,
			"SELECT total, * FROM t ORDER BY total DESC",
		},
		{
			"3 ordinal after star kept without caller ordinal", "SELECT * FROM t ORDER BY 1", total, true,
			"SELECT * FROM t ORDER BY total DESC, 1",
		},
		{
			"3 ordinal in union", "SELECT id, total FROM t1 UNION ALL SELECT id, total FROM t2 ORDER BY 2, 1", total, true,
			"SELECT id, total FROM t1 UNION ALL SELECT id, total FROM t2 ORDER BY total DESC, 1",
		},
		{
			"3 ordinal in parenthesized query", "(SELECT id, total FROM t) ORDER BY 2", total, true,
			"(SELECT id, total FROM t) ORDER BY total DESC",
		},
		{
			"1 pipe ordinal", "FROM t |> SELECT id, total |> ORDER BY 1, 2", total, true,
			"FROM t |> SELECT id, total |> ORDER BY total DESC, 1",
		},
		{
			"1 pipe aggregate ordinal", "FROM t |> AGGREGATE COUNT(*) AS total GROUP BY id |> ORDER BY 2, 1", total, true,
			"FROM t |> AGGREGATE COUNT(*) AS total GROUP BY id |> ORDER BY total DESC, 1",
		},
	}

	for _, c := range cases {
		edits, err := Plan(c.before, c.path, c.desc)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)

			continue
		}

		if got := Apply(c.before, edits); got != c.after {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.after)
		}
	}
}

func TestPlanRefusals(t *testing.T) {
	cases := map[string]string{
		"SELECT id FROM {{ ref('t') }}":                      "template tags",
		"IF TRUE THEN SELECT 1 AS total; END IF":             "control flow",
		"BEGIN SELECT 1 AS total; END":                       "control flow",
		"CALL p(); SELECT 1 AS total":                        "control flow",
		"EXECUTE IMMEDIATE 'SELECT 1'":                       "control flow",
		"UPDATE t SET x = 1 WHERE TRUE":                      "not a query",
		"CREATE TABLE t2 AS SELECT 1 AS total":               "not a query",
		"SELECT * FROM o JOIN c ON o.cid = c.id":             "* from a join",
		"SELECT COUNT(*), k FROM t GROUP BY k":               "no name",
		"FROM t |> AGGREGATE COUNT(*) DESC GROUP BY total":   "expression without a name",
		"FROM t |> AGGREGATE COUNT(*) GROUP BY k |> LIMIT 3": "no name",
		"SELECT FROM": "does not parse",
		strings.Repeat(" ", sqlast.MaxSQLBytes) + "SELECT 1": "over 1 MiB",
	}

	for sql, want := range cases {
		_, err := Plan(sql, p("total"), true)

		var r *RefusalError
		if !errors.As(err, &r) || !strings.Contains(r.Reason, want) {
			t.Errorf("%.40q: %v, want a refusal with %q", sql, err, want)
		}
	}

	// Controls: named columns plan, also over a join or after a pipe
	// step whose columns bqui cannot list.
	for _, sql := range []string{
		"SELECT 1 AS total",
		"SELECT o.id, c.total FROM o JOIN c ON o.cid = c.id",
		"SELECT COUNT(*) AS total, k FROM t GROUP BY k",
		"SELECT k, COUNT(*) AS n FROM t GROUP BY k",
		"SELECT * FROM t",
		"FROM t |> EXTEND v * 2 AS total",
	} {
		col := p("total")
		if strings.HasPrefix(sql, "SELECT k,") {
			col = p("k")
		}

		if _, err := Plan(sql, col, true); err != nil {
			t.Errorf("control %q: %v", sql, err)
		}
	}

	// Duplicate output names and SELECT *, expr over a join must be refused.
	for _, tc := range []struct {
		sql, col, want string
	}{
		{"SELECT 1 AS x, 2 AS x", "x", "more than once"},
		{"SELECT 1 AS X, 2 AS x", "x", "more than once"},
		{"FROM t |> AGGREGATE COUNT(*) AS k GROUP BY k", "k", "more than once"},
		{"FROM orders |> AGGREGATE COUNT(*) AS cnt GROUP BY a.status ASC, b.status DESC", "cnt", "more than once"},
		{"SELECT *, a.id FROM t1 AS a JOIN t2 AS b ON a.id = b.id", "id", "* from a join"},
	} {
		_, err := Plan(tc.sql, p(tc.col), true)

		var r *RefusalError
		if !errors.As(err, &r) || !strings.Contains(r.Reason, tc.want) {
			t.Errorf("%q (%s): err=%v, want refusal with %q", tc.sql, tc.col, err, tc.want)
		}
	}

	// Pipe AGGREGATE group key remains orderable when unique.
	if edits, err := Plan("FROM t |> AGGREGATE COUNT(*) AS n GROUP BY k", p("k"), true); err != nil {
		t.Errorf("pipe aggregate unique group key: %v", err)
	} else if got := Apply("FROM t |> AGGREGATE COUNT(*) AS n GROUP BY k", edits); got != "FROM t |> AGGREGATE COUNT(*) AS n GROUP BY k |> ORDER BY k DESC" {
		t.Errorf("pipe aggregate unique group key = %q", got)
	}
}

// FuzzPlan: Plan never panics, and an edit only inserts, or replaces
// bytes inside an ORDER BY or an AGGREGATE's ordering, never past the
// input.
func FuzzPlan(f *testing.F) {
	for _, s := range []string{
		"SELECT a FROM t", "FROM t |> ORDER BY a", "SELECT a FROM t LIMIT 3",
		"FROM t |> AGGREGATE COUNT(*) AS n GROUP AND ORDER BY k", "SELECT a FROM t ORDER BY a DESC; -- x",
	} {
		f.Add(s, "a", true)
	}

	f.Fuzz(func(t *testing.T, sql, col string, desc bool) {
		if len(sql) > 4096 || col == "" {
			return
		}

		edits, err := Plan(sql, []string{col}, desc)
		if err != nil {
			return
		}

		for i, e := range edits {
			if e.Start < 0 || e.End < e.Start || e.End > len(sql) || (i > 0 && e.Start < edits[i-1].End) {
				t.Fatalf("bad edit %+v in %q", e, sql)
			}
		}
	})
}

// TestPlanAt: a run trims the query's first-line indentation; the added
// line still gets it.
func TestPlanAt(t *testing.T) {
	sql := "SELECT id,\n         total\n    FROM t" // as sent; the document had "  " before it

	edits, err := PlanAt(sql, "  ", p("total"), true)
	if err != nil {
		t.Fatal(err)
	}

	if got := Apply(sql, edits); got != sql+"\n  ORDER BY total DESC" {
		t.Errorf("got %q", got)
	}

	// Control: without the indent the line starts at column 0.
	edits, _ = Plan(sql, p("total"), true)
	if got := Apply(sql, edits); got != sql+"\nORDER BY total DESC" {
		t.Errorf("control: %q", got)
	}
}

// TestPlanAtOrdinal: with the clicked column's 1-based top-level position,
// ordinal keys are deduplicated even across SELECT *.
func TestPlanAtOrdinal(t *testing.T) {
	cases := []struct {
		name, before string
		path         []string
		ordinal      int
		desc         bool
		after        string
	}{
		{"star match first", "SELECT * FROM t ORDER BY 1, 2", p("id"), 1, true, "SELECT * FROM t ORDER BY id DESC, 2"},
		{"star match second", "SELECT * FROM t ORDER BY 1, 2", p("total"), 2, true, "SELECT * FROM t ORDER BY total DESC, 1"},
		{
			"star keeps collate on matched ordinal", "SELECT * FROM t ORDER BY 1 COLLATE 'und:ci', 2", p("id"), 1, true,
			"SELECT * FROM t ORDER BY id COLLATE 'und:ci' DESC, 2",
		},
		{
			"struct leaf never matches top-level ordinal", "SELECT s, total FROM t ORDER BY 1, 2", p("s", "f"), 1, true,
			"SELECT s, total FROM t ORDER BY s.f DESC, 1, 2",
		},
		{
			"explicit select list takes precedence over caller ordinal", "SELECT id, total FROM t ORDER BY 1, 2", p("total"), 5, true,
			"SELECT id, total FROM t ORDER BY total DESC, 1",
		},
	}

	for _, c := range cases {
		edits, err := PlanAtOrdinal(c.before, "", c.path, c.ordinal, c.desc)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)

			continue
		}

		if got := Apply(c.before, edits); got != c.after {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.after)
		}
	}
}

// TestPlanPipeAggregateKeysAfterAggregate: a sort after |> AGGREGATE names its group keys by their
// output names: the range variable o and the struct s are out of scope
// there.
func TestPlanPipeAggregateKeysAfterAggregate(t *testing.T) {
	sqlRange := "FROM orders AS o |> AGGREGATE COUNT(*) AS cnt GROUP BY o.status ASC"
	edits1, err := Plan(sqlRange, []string{"status"}, true)
	if err != nil {
		t.Fatalf("Plan(%q) unexpected err: %v", sqlRange, err)
	}
	got1 := Apply(sqlRange, edits1)
	want1 := "FROM orders AS o |> AGGREGATE COUNT(*) AS cnt GROUP BY o.status |> ORDER BY status DESC"
	if got1 != want1 {
		t.Errorf("Plan leaked out-of-scope range variable o.status and failed to deduplicate status:\n  got:  %s\n  want: %s", got1, want1)
	}

	sqlStruct := "FROM orders |> AGGREGATE COUNT(*) AS cnt GROUP BY s.field ASC"
	edits2, err := Plan(sqlStruct, []string{"cnt"}, true)
	if err != nil {
		t.Fatalf("Plan(%q) unexpected err: %v", sqlStruct, err)
	}
	got2 := Apply(sqlStruct, edits2)
	if strings.Contains(got2, "|> ORDER BY cnt DESC, s.field") {
		t.Fatalf("Plan emitted unprojected struct path s.field after |> AGGREGATE (only 'field' is in scope):\n  got:  %s\n  want: FROM orders |> AGGREGATE COUNT(*) AS cnt GROUP BY s.field |> ORDER BY cnt DESC, field ASC", got2)
	}
}
