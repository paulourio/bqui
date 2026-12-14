package sqlorder

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestValidateWindowSize(t *testing.T) {
	t.Parallel()

	okCases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"   \t ", 0},
		{"1", 1},
		{" 4 ", 4},
		{"10000000", MaxWindowSize},
	}

	for _, c := range okCases {
		got, err := ValidateWindowSize(c.in)
		if err != nil || got != c.want {
			t.Errorf("ValidateWindowSize(%q) = (%d, %v), want (%d, nil)", c.in, got, err, c.want)
		}
	}

	badCases := []string{
		"0",
		"-1",
		"+4",
		"2.5",
		"abc",
		"4 rows",
		"10000001",
		strings.Repeat("9", 33),
	}

	for _, in := range badCases {
		if _, err := ValidateWindowSize(in); err == nil {
			t.Errorf("ValidateWindowSize(%q) = nil error, want error", in)
		}
	}
}

func TestDeriveAlias(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		kind     ExtendKind
		colPath  []string
		win      int
		existing []string
		want     string
	}{
		{"avg", ExtendRollingMean, p("total"), 4, []string{"order_id", "total"}, "avg_total"},
		{"max", ExtendRollingMax, p("total"), 0, []string{"total"}, "max_total"},
		{"acc", ExtendAccSum, p("total"), 0, []string{"total"}, "acc_total"},
		{"ecdf", ExtendECDF, p("total"), 0, []string{"total"}, "ecdf_total"},
		{"struct path", ExtendRollingMean, p("s", "amt"), 4, nil, "avg_s_amt"},
		{"special chars", ExtendRollingMean, p("my col$1"), 0, nil, "avg_my_col_1"},
		{"collision uses window", ExtendRollingMean, p("total"), 4, []string{"avg_total"}, "avg_total_4"},
		{"collision window taken", ExtendRollingMean, p("total"), 4, []string{"avg_total", "AVG_TOTAL_4"}, "avg_total_2"},
		{"unbounded collision", ExtendRollingMax, p("total"), 0, []string{"max_total", "max_total_2"}, "max_total_3"},
	}

	for _, c := range cases {
		if got := DeriveAlias(c.kind, c.colPath, c.win, c.existing); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	longCol := strings.Repeat("a", 310)
	if got := DeriveAlias(ExtendRollingMean, p(longCol), 4, []string{"avg_" + strings.Repeat("a", maxAliasBase-4)}); len(got) > maxAliasBytes {
		t.Errorf("long alias length = %d, want <= %d", len(got), maxAliasBytes)
	}
}

func TestInferOrderBy(t *testing.T) {
	t.Parallel()

	cols := []string{"order_id", "created_at", "total", "customer.name"}

	cases := []struct {
		name string
		sql  string
		cols []string
		want string
	}{
		{"none", "SELECT order_id, total FROM t", cols, ""},
		{"simple", "SELECT order_id, total FROM t ORDER BY created_at DESC, order_id", cols, "created_at DESC, order_id"},
		{"qualified", "SELECT o.order_id, o.total FROM orders AS o ORDER BY o.total DESC", cols, "total DESC"},
		{"nulls preserved when non-default", "SELECT order_id, total FROM t ORDER BY total NULLS LAST", cols, "total NULLS LAST"},
		{"nulls omitted when default", "SELECT order_id, total FROM t ORDER BY total DESC NULLS LAST", cols, "total DESC"},
		{"ordinal resolved", "SELECT order_id, total FROM t ORDER BY 2 DESC", cols, "total DESC"},
		{"ordinal after unnamed expr", "SELECT COUNT(*), total FROM t GROUP BY total ORDER BY 2 DESC", cols, "total DESC"},
		{"ordinal in pipe aggregate", "FROM t |> AGGREGATE SUM(total) AS total GROUP BY order_id |> ORDER BY 1, 2 DESC", cols, "order_id, total DESC"},
		{"unprojected column excluded", "SELECT order_id, total FROM t ORDER BY hidden_col", cols, ""},
		{"pipe order by", "FROM t |> EXTEND total * 2 AS t2 |> ORDER BY order_id DESC", append(cols, "t2"), "order_id DESC"},
		{"pipe order dropped by extend", "FROM t |> ORDER BY order_id |> EXTEND total * 2 AS t2", append(cols, "t2"), ""},
		{"limit after pipe order keeps order", "FROM t |> ORDER BY total DESC |> LIMIT 10", cols, "total DESC"},
		{"aggregate group and order", "FROM t |> AGGREGATE SUM(total) AS total GROUP AND ORDER BY order_id", cols, "order_id"},
		{"expr order", "SELECT order_id, created_at FROM t ORDER BY DATE(created_at) DESC", cols, "DATE(created_at) DESC"},
	}

	for _, c := range cases {
		if got := InferOrderBy(c.sql, c.cols); got != c.want {
			t.Errorf("%s: InferOrderBy(%q) = %q, want %q", c.name, c.sql, got, c.want)
		}
	}
}

func TestParseOrderBy(t *testing.T) {
	t.Parallel()

	cols := []string{"order_id", "created_at", "total", "order", "my col", "customer.tier"}

	okCases := []struct {
		in   string
		want string
	}{
		{"total", "total"},
		{"foo desc,bar ", "foo DESC, bar"},
		{"total desc, order_id ", "total DESC, order_id"},
		{"created_at nulls last", "created_at NULLS LAST"},
		{"  ORDER BY created_at DESC , order_id ASC NULLS FIRST , ", "created_at DESC, order_id ASC NULLS FIRST"},
		{"order desc", "`order` DESC"},
		{"my col nulls last", "`my col` NULLS LAST"},
		{"customer.tier desc", "customer.tier DESC"},
		{"DATE(created_at), order_id desc", "DATE(created_at), order_id DESC"},
	}

	for _, c := range okCases {
		// "foo desc,bar " tests without cols restriction (lazy unknown-col not checked when cols==nil).
		useCols := cols
		if strings.Contains(c.in, "foo") {
			useCols = nil
		}

		items, err := ParseOrderBy(c.in, useCols)
		if err != nil {
			t.Errorf("ParseOrderBy(%q) unexpected err: %v", c.in, err)

			continue
		}

		if got := formatOrderItems(items, keywords{}); got != c.want {
			t.Errorf("ParseOrderBy(%q) formatted = %q, want %q", c.in, got, c.want)
		}
	}

	badCases := []struct {
		in   string
		cols []string
		want string
	}{
		{"", cols, "required"},
		{"  ,  ", cols, "required"},
		{"ORDER BY ", cols, "required"},
		{"missing_col", cols, "Unknown column"},
		{"total; SELECT 1", cols, "invalid"},
		{"total LIMIT 5", cols, "invalid"},
		{"1 DESC", cols, "positions"},
		{strings.Repeat("a", MaxOrderByBytes+1), cols, "exceeds"},
	}

	for _, c := range badCases {
		_, err := ParseOrderBy(c.in, c.cols)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ParseOrderBy(%q) err = %v, want substring %q", c.in, err, c.want)
		}
	}
}

func TestPlanExtend(t *testing.T) {
	t.Parallel()

	ordAbc := []OrderItem{OrderItemForPath(p("abc"), false)}
	ordAbcDesc := []OrderItem{OrderItemForPath(p("abc"), true)}

	cases := []struct {
		name   string
		before string
		spec   ExtendSpec
		after  string
	}{
		{
			name:   "classic same order by dropped",
			before: "select id, abc, total from x order by abc",
			spec:   ExtendSpec{Kind: ExtendRollingMean, ColPath: p("total"), Alias: "avg_total", WindowSize: 4, OrderBy: ordAbc},
			after:  "select id, abc, total from x |> extend avg(total) over (order by abc rows between 3 preceding and current row) as avg_total |> order by abc",
		},
		{
			name:   "pipe order by replaced",
			before: "select id, abc, total from x |> order by abc",
			spec:   ExtendSpec{Kind: ExtendRollingMax, ColPath: p("total"), Alias: "max_total", WindowSize: 0, OrderBy: ordAbc},
			after:  "select id, abc, total from x |> extend max(total) over (order by abc rows between unbounded preceding and current row) as max_total |> order by abc",
		},
		{
			name:   "pipe order by with limit preserved",
			before: "select id, abc, total from x |> order by abc |> limit 10",
			spec:   ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "acc_total", OrderBy: ordAbc},
			after:  "select id, abc, total from x |> order by abc |> limit 10 |> extend sum(total) over (order by abc rows between unbounded preceding and current row) as acc_total |> order by abc",
		},
		{
			name:   "classic order by with limit preserved",
			before: "SELECT id, abc, total FROM x ORDER BY abc LIMIT 10",
			spec:   ExtendSpec{Kind: ExtendRollingMean, ColPath: p("total"), Alias: "avg_total", WindowSize: 1, OrderBy: ordAbc},
			after:  "SELECT id, abc, total FROM x ORDER BY abc LIMIT 10 |> EXTEND AVG(total) OVER (ORDER BY abc ROWS BETWEEN CURRENT ROW AND CURRENT ROW) AS avg_total |> ORDER BY abc",
		},
		{
			name:   "different order by preserved",
			before: "SELECT id, abc, total FROM x ORDER BY id DESC",
			spec:   ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "acc_total", OrderBy: ordAbc},
			after:  "SELECT id, abc, total FROM x ORDER BY id DESC |> EXTEND SUM(total) OVER (ORDER BY abc ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS acc_total |> ORDER BY abc",
		},
		{
			name:   "semantic null equivalence drops order by",
			before: "SELECT id, abc, total FROM x ORDER BY abc ASC NULLS FIRST",
			spec:   ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "acc_total", OrderBy: ordAbc},
			after:  "SELECT id, abc, total FROM x |> EXTEND SUM(total) OVER (ORDER BY abc ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS acc_total |> ORDER BY abc",
		},
		{
			name:   "table-qualified order by matches unqualified",
			before: "SELECT o.id, o.abc, o.total FROM x AS o ORDER BY o.abc DESC",
			spec:   ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "acc_total", OrderBy: ordAbcDesc},
			after:  "SELECT o.id, o.abc, o.total FROM x AS o |> EXTEND SUM(total) OVER (ORDER BY abc DESC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS acc_total |> ORDER BY abc DESC",
		},
		{
			name:   "ecdf null safe",
			before: "SELECT id, total FROM x",
			spec:   ExtendSpec{Kind: ExtendECDF, ColPath: p("total"), Alias: "ecdf_total", OrderBy: []OrderItem{OrderItemForPath(p("total"), false)}},
			after:  "SELECT id, total FROM x |> EXTEND IF(total IS NULL, NULL, CUME_DIST() OVER (PARTITION BY total IS NULL ORDER BY total)) AS ecdf_total |> ORDER BY total",
		},
		{
			name:   "multiline indentation and trailing comment",
			before: "SELECT id,\n       abc,\n       total\n  FROM x\n ORDER BY abc; -- keep comment",
			spec:   ExtendSpec{Kind: ExtendRollingMean, ColPath: p("total"), Alias: "avg_total", WindowSize: 4, OrderBy: ordAbc},
			after:  "SELECT id,\n       abc,\n       total\n  FROM x\n|> EXTEND AVG(total) OVER (ORDER BY abc ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS avg_total\n|> ORDER BY abc; -- keep comment",
		},
		{
			name:   "comment above classic order by preserved",
			before: "SELECT id,\n       abc,\n       total\n  FROM x\n  -- sort by abc\n  ORDER BY abc",
			spec:   ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "acc_total", OrderBy: ordAbc},
			after:  "SELECT id,\n       abc,\n       total\n  FROM x\n  -- sort by abc\n|> EXTEND SUM(total) OVER (ORDER BY abc ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS acc_total\n|> ORDER BY abc",
		},
		{
			name:   "chaining two extends drops middle order by",
			before: "SELECT id, abc, total FROM x |> EXTEND AVG(total) OVER (ORDER BY abc ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS avg_total |> ORDER BY abc",
			spec:   ExtendSpec{Kind: ExtendRollingMax, ColPath: p("total"), Alias: "max_total", WindowSize: 4, OrderBy: ordAbc},
			after:  "SELECT id, abc, total FROM x |> EXTEND AVG(total) OVER (ORDER BY abc ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS avg_total |> EXTEND MAX(total) OVER (ORDER BY abc ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS max_total |> ORDER BY abc",
		},
		{
			name:   "aggregate group and order dropped when matching",
			before: "FROM x |> AGGREGATE SUM(total) AS total GROUP AND ORDER BY abc",
			spec:   ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "acc_total", OrderBy: ordAbc},
			after:  "FROM x |> AGGREGATE SUM(total) AS total GROUP BY abc |> EXTEND SUM(total) OVER (ORDER BY abc ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS acc_total |> ORDER BY abc",
		},
		{
			name:   "union all parenthesized before pipe",
			before: "SELECT 1 AS abc, 10 AS total UNION ALL SELECT 2 AS abc, 20 AS total ORDER BY abc",
			spec:   ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "acc_total", OrderBy: ordAbc},
			after:  "(SELECT 1 AS abc, 10 AS total UNION ALL SELECT 2 AS abc, 20 AS total) |> EXTEND SUM(total) OVER (ORDER BY abc ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS acc_total |> ORDER BY abc",
		},
		{
			name:   "struct leaf and reserved column name",
			before: "SELECT `order`, s FROM x",
			spec:   ExtendSpec{Kind: ExtendRollingMean, ColPath: p("s", "amt"), Alias: "avg_s_amt", WindowSize: 2, OrderBy: []OrderItem{OrderItemForPath(p("order"), true)}},
			after:  "SELECT `order`, s FROM x |> EXTEND AVG(s.amt) OVER (ORDER BY `order` DESC ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS avg_s_amt |> ORDER BY `order` DESC",
		},
	}

	for _, c := range cases {
		edits, err := PlanExtend(c.before, c.spec)
		if err != nil {
			t.Errorf("%s: PlanExtend error: %v", c.name, err)

			continue
		}

		if got := Apply(c.before, edits); got != c.after {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.after)
		}
	}
}

func TestPlanExtendRefusals(t *testing.T) {
	t.Parallel()

	spec := ExtendSpec{
		Kind:       ExtendRollingMean,
		ColPath:    p("total"),
		Alias:      "avg_total",
		WindowSize: 4,
		OrderBy:    []OrderItem{OrderItemForPath(p("id"), false)},
	}

	cases := map[string]string{
		"SELECT AS STRUCT 1 AS id, 2 AS total":   "value table",
		"SELECT COUNT(*), id FROM t GROUP BY id": "no name",
		"SELECT 1 AS total, 2 AS total":          "more than once",
		"IF TRUE THEN SELECT 1 AS total; END IF": "control flow",
	}

	for sql, want := range cases {
		_, err := PlanExtend(sql, spec)

		var r *RefusalError
		if !errors.As(err, &r) || !strings.Contains(r.Reason, want) {
			t.Errorf("%q: err = %v, want RefusalError containing %q", sql, err, want)
		}
	}
}

func TestPlanExtendAt(t *testing.T) {
	t.Parallel()

	sql := "SELECT id,\n       total\n  FROM t"
	spec := ExtendSpec{
		Kind:    ExtendAccSum,
		ColPath: p("total"),
		Alias:   "acc_total",
		OrderBy: []OrderItem{OrderItemForPath(p("id"), false)},
	}

	edits, err := PlanExtendAt(sql, "  ", spec)
	if err != nil {
		t.Fatal(err)
	}

	want := sql + "\n  |> EXTEND SUM(total) OVER (ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS acc_total\n  |> ORDER BY id"
	if got := Apply(sql, edits); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func FuzzParseOrderBy(f *testing.F) {
	for _, s := range []string{"a", "foo desc,bar ", "bar nulls last", "order by a, b desc", "DATE(ts) nulls first"} {
		f.Add(s)
	}

	cols := []string{"a", "foo", "bar", "order", "my col"}

	f.Fuzz(func(_ *testing.T, input string) {
		if len(input) > MaxOrderByBytes+32 {
			return
		}

		_, _ = ParseOrderBy(input, cols)
	})
}

func FuzzPlanExtend(f *testing.F) {
	for _, s := range []string{
		"SELECT id, total FROM t",
		"SELECT id, total FROM t ORDER BY id",
		"FROM t |> ORDER BY id",
		"SELECT id, total FROM t UNION ALL SELECT id, total FROM t2",
	} {
		f.Add(s, 4)
	}

	spec := ExtendSpec{
		Kind:    ExtendRollingMean,
		ColPath: p("total"),
		Alias:   "avg_total",
		OrderBy: []OrderItem{OrderItemForPath(p("id"), false)},
	}

	f.Fuzz(func(t *testing.T, sql string, win int) {
		if len(sql) > 4096 || win < 0 || win > MaxWindowSize {
			return
		}

		sp := spec
		sp.WindowSize = win

		edits, err := PlanExtend(sql, sp)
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

// TestJoinedTableKeyIsNotProjectedColumn: ORDER BY o2.id, on a joined table's column that is not projected, is
// not the projected o1.id: Analyze and InferOrderBy do not read it as
// id, and PlanExtend ordered by id keeps the query's ORDER BY o2.id.
func TestJoinedTableKeyIsNotProjectedColumn(t *testing.T) {
	sql := "SELECT o1.id, o2.name FROM orders AS o1 LEFT JOIN users AS o2 ON o1.parent_id = o2.id ORDER BY o2.id"

	// Analyze does not read ORDER BY o2.id as the projected o1.id.
	ord := Analyze(sql)
	if len(ord.Keys) > 0 && len(ord.Keys[0].Path) == 1 && strings.EqualFold(ord.Keys[0].Path[0], "id") {
		t.Errorf("Analyze(%q) falsely attributed ORDER BY o2.id to projected column o1.id: got Keys=%+v", sql, ord.Keys)
	}

	// InferOrderBy infers nothing for the unprojected o2.id.
	if inferred := InferOrderBy(sql, []string{"id", "name"}); inferred != "" {
		t.Errorf("InferOrderBy(%q) = %q, want \"\"", sql, inferred)
	}

	// PlanExtend ordered by id (o1.id) keeps ORDER BY o2.id.
	items, err := ParseOrderBy("id", []string{"id", "name"})
	if err != nil {
		t.Fatalf("ParseOrderBy(\"id\") unexpected err: %v", err)
	}
	spec := ExtendSpec{
		Kind:    ExtendRollingMean,
		ColPath: []string{"id"},
		Alias:   "avg_id",
		OrderBy: items,
	}
	edits, err := PlanExtend(sql, spec)
	if err != nil {
		t.Fatalf("PlanExtend unexpected err: %v", err)
	}
	rewritten := Apply(sql, edits)
	if !strings.Contains(rewritten, "ORDER BY o2.id") {
		t.Fatalf("PlanExtend deleted ORDER BY o2.id and silently replaced window/output order with o1.id:\n%s", rewritten)
	}
}

// TestExpressionKeysAndUnnamedUnionColumn: InferOrderBy over a pipe AGGREGATE with an expression group
// key writes no empty key, and Plan refuses a set operation's unnamed
// column (f0_) instead of ordering by a name it does not have.
func TestExpressionKeysAndUnnamedUnionColumn(t *testing.T) {
	sqlAgg := "FROM orders |> AGGREGATE COUNT(*) AS cnt GROUP BY EXTRACT(YEAR FROM ts) ASC, status ASC"
	inferred := InferOrderBy(sqlAgg, []string{"cnt", "status"})
	if strings.HasPrefix(strings.TrimSpace(inferred), ",") {
		t.Errorf("InferOrderBy(%q) returned syntactically invalid ORDER BY %q", sqlAgg, inferred)
	}

	sqlUnion := "SELECT a + 1, b FROM t1 UNION ALL SELECT c, d FROM t2"
	edits, err := Plan(sqlUnion, []string{"f0_"}, false)
	if err == nil {
		t.Fatalf("Plan(%q, [\"f0_\"]) should refuse unnamed expression column, but produced invalid SQL:\n  %s",
			sqlUnion, Apply(sqlUnion, edits))
	}
}

// TestPlanExtendCollateAfterMultibyteText: a key whose text before COLLATE changes length when upper-cased
// ('ı' is 2 bytes, "I" is 1) still splits at COLLATE: PlanExtend writes
// valid UTF-8 and drops the redundant trailing ORDER BY.
func TestPlanExtendCollateAfterMultibyteText(t *testing.T) {
	sql := "SELECT a, b FROM t ORDER BY CONCAT(a, 'ııııı') COLLATE 'und:ci'"
	items, err := ParseOrderBy("CONCAT(a, 'ııııı') COLLATE 'und:ci'", []string{"a", "b"})
	if err != nil {
		t.Fatalf("ParseOrderBy unexpected err: %v", err)
	}
	spec := ExtendSpec{
		Kind:    ExtendRollingMean,
		ColPath: []string{"a"},
		Alias:   "avg_a",
		OrderBy: items,
	}
	edits, err := PlanExtend(sql, spec)
	if err != nil {
		t.Fatalf("PlanExtend unexpected err: %v", err)
	}
	got := Apply(sql, edits)
	if !utf8.ValidString(got) {
		t.Fatalf("PlanExtend produced invalid UTF-8:\n  got: %q", got)
	}
	if strings.Count(got, "ORDER BY CONCAT(a, 'ııııı') COLLATE 'und:ci'") > 2 {
		t.Fatalf("keyExprText UTF-8 byte-offset shift prevented PlanExtend from dropping redundant trailing ORDER BY:\n  got: %s", got)
	}
}
