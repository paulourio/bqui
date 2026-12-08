package sqlmap

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func mustIndex(t *testing.T, sql string) *Doc {
	t.Helper()

	d, err := Index(sql)
	if err != nil {
		t.Fatalf("Index: %v", err)
	}

	if d.Cut != CutNone {
		t.Fatalf("Index cut: %v", d.Cut)
	}

	return d
}

func texts[T any](d *Doc, xs []T, span func(T) Span) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		out = append(out, d.Text(span(x)))
	}

	return out
}

func TestIndexSpans(t *testing.T) {
	t.Parallel()

	const sql = "-- café ünïcode ☃\nCREATE TEMPORARY TABLE corpus_totals AS\n" +
		"SELECT corpus AS corpus_nm, corpus_date, SUM(word_count) AS total, COUNT(DISTINCT word) AS uniq,\n" +
		"  ARRAY_AGG(word ORDER BY word_count DESC LIMIT 5) AS top, SAFE.PARSE_DATE('%Y', 'x') AS y, COUNT(*) AS n\n" +
		"FROM `bigquery-public-data.samples.shakespeare`\nGROUP BY ALL"

	d := mustIndex(t, sql)

	if got := strings.Join(d.Target.Path, "."); got != "corpus_totals" {
		t.Errorf("target = %q", got)
	}

	if got := d.Text(d.Sources[0].Span); got != "`bigquery-public-data.samples.shakespeare`" {
		t.Errorf("source span = %q", got)
	}

	if got := d.Sources[0].Path; !slices.Equal(got, []string{"bigquery-public-data", "samples", "shakespeare"}) {
		t.Errorf("source path = %q", got)
	}

	calls := texts(d, d.Calls, func(c Call) Span { return c.Span })
	want := []string{
		"SUM(word_count)", "COUNT(DISTINCT word)", "ARRAY_AGG(word ORDER BY word_count DESC LIMIT 5)",
		"SAFE.PARSE_DATE('%Y', 'x')", "COUNT(*)",
	}

	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %q, want %q", calls, want)
	}

	arr := d.Calls[2]
	if !arr.Agg || !slices.Equal(arr.OrderDir, []bool{true}) || arr.LimitLit != "5" || !slices.Equal(arr.Args, []string{"word", "word_count"}) {
		t.Errorf("ARRAY_AGG = %+v", arr)
	}

	if c := d.Calls[1]; !c.Distinct || !c.Agg || !slices.Equal(c.Args, []string{"word"}) {
		t.Errorf("COUNT(DISTINCT) = %+v", c)
	}

	if c := d.Calls[3]; c.Name != "PARSE_DATE" || !c.Safe || c.Agg || !slices.Equal(c.Lits, []string{"%Y", "x"}) {
		t.Errorf("SAFE.PARSE_DATE = %+v", c)
	}

	if c := d.Calls[4]; !slices.Equal(c.Args, []string{"*"}) {
		t.Errorf("COUNT(*) args = %q", c.Args)
	}

	g := d.Groups[0]
	if !g.All || d.Text(g.Span) != "GROUP BY ALL" {
		t.Errorf("group = %+v %q", g, d.Text(g.Span))
	}

	// GROUP BY ALL groups by the select items with no aggregate.
	if got := g.Items; len(got) != 2 || !slices.Equal(got[0], []string{"corpus"}) || !slices.Equal(got[1], []string{"corpus_date"}) {
		t.Errorf("group items = %q", got)
	}

	refs := texts(d, d.Refs, func(r Ref) Span { return r.Span })
	if !slices.Contains(refs, "corpus") || !slices.Contains(refs, "word_count") || slices.Contains(refs, "SUM") {
		t.Errorf("refs = %q", refs)
	}

	// Offsets are bytes into the text, comment included.
	if off := strings.Index(sql, "corpus AS"); int(d.Refs[0].Span.Start) != off {
		t.Errorf("first ref at %d, want %d", d.Refs[0].Span.Start, off)
	}
}

func TestIndexJoins(t *testing.T) {
	t.Parallel()

	d := mustIndex(t, "SELECT t.a, u.b FROM `p.d.t` t JOIN p.d.u AS u ON t.k = u.k AND u.x > 3 "+
		"LEFT OUTER JOIN p.d.v USING (k) CROSS JOIN UNNEST(t.arr) AS e WITH OFFSET o, p.d.w")

	got := texts(d, d.Joins, func(j Join) Span { return j.Span })
	want := []string{"JOIN p.d.u AS u ON t.k = u.k AND u.x > 3", "LEFT OUTER JOIN p.d.v USING (k)", "CROSS JOIN UNNEST(t.arr) AS e WITH OFFSET o", ", p.d.w"}

	if !slices.Equal(got, want) {
		t.Fatalf("joins = %q, want %q", got, want)
	}

	types := []JoinFamily{JoinInner, JoinOuter, JoinCross, JoinComma}
	for i, j := range d.Joins {
		if j.Type != types[i] {
			t.Errorf("join %d type = %v, want %v", i, j.Type, types[i])
		}
	}

	if j := d.Joins[0]; len(j.Pairs) != 1 || j.Pairs[0] != [2]string{"k", "k"} || !j.Other {
		t.Errorf("join 0 = %+v", j)
	}

	if j := d.Joins[1]; len(j.Pairs) != 1 || j.Pairs[0] != [2]string{"k", "k"} {
		t.Errorf("USING pairs = %+v", j.Pairs)
	}

	kinds := make([]SourceKind, 0, len(d.Sources))
	for _, s := range d.Sources {
		kinds = append(kinds, s.Kind)
	}

	if !slices.Equal(kinds, []SourceKind{SrcTable, SrcTable, SrcTable, SrcUnnest, SrcUnnest, SrcTable}) {
		t.Errorf("source kinds = %v", kinds)
	}

	if p := d.Preds; len(p) != 1 || d.Text(p[0].Span) != "u.x > 3" || p[0].Op != OpGt || !slices.Equal(p[0].Lits, []string{"3"}) || p[0].Clause != InOn {
		t.Errorf("ON preds = %+v", p)
	}

	// t.arr inside UNNEST is t's column.
	for _, r := range d.Refs {
		if d.Text(r.Span) == "t.arr" && (r.Qual != "t" || r.Col != "arr" || r.Src != 0) {
			t.Errorf("t.arr ref = %+v", r)
		}
	}
}

func TestIndexScopes(t *testing.T) {
	t.Parallel()

	sql := "WITH a AS (SELECT k, v AS w FROM p.d.t), s AS (SELECT * FROM a) " + //nolint:unqueryvet // a star CTE is the case under test
		"SELECT a.k, x.e, rec.f, t2.rec.g, (SELECT MAX(z) FROM p.d.u WHERE u.k = a.k) AS m " +
		"FROM a, s, p.d.t2, UNNEST(a.arr) AS x, a.arr2 AS y"
	d := mustIndex(t, sql)

	byText := map[string]Source{}
	for _, s := range d.Sources {
		byText[d.Text(s.Span)] = s
	}

	if s := byText["a"]; s.Kind != SrcCTE || !slices.Equal(s.Cols, []string{"k", "w"}) || s.Def < 0 {
		t.Errorf("CTE a = %+v", s)
	}

	if s := byText["s"]; s.Kind != SrcCTE || s.Cols != nil {
		t.Errorf("CTE s (star) = %+v", s)
	}

	if s := byText["a.arr2"]; s.Kind != SrcUnnest || s.Alias != "y" {
		t.Errorf("array path = %+v", s)
	}

	refs := map[string]Ref{}
	for _, r := range d.Refs {
		refs[d.Text(r.Span)] = r
	}

	checks := []struct {
		text, qual, col, field string
	}{
		{"a.k", "a", "k", ""},
		{"x.e", "x", "e", ""},
		{"rec.f", "", "rec", "f"},
		{"t2.rec.g", "t2", "rec", "g"},
		{"u.k", "u", "k", ""},
		{"z", "", "z", ""},
	}

	for _, c := range checks {
		r, ok := refs[c.text]
		if !ok || r.Qual != c.qual || r.Col != c.col || r.Field != c.field {
			t.Errorf("ref %q = %+v (found %v), want qual %q col %q field %q", c.text, r, ok, c.qual, c.col, c.field)
		}
	}

	// The correlated a.k inside the subquery names the outer a.
	var corr []Ref
	for _, r := range d.Refs {
		if d.Text(r.Span) == "a.k" {
			corr = append(corr, r)
		}
	}

	if len(corr) != 2 || corr[0].Src != corr[1].Src || corr[0].Block == corr[1].Block {
		t.Errorf("correlated refs = %+v", corr)
	}

	// MAX's arguments leave out nothing of its own and the subquery's
	// columns stay out of the outer item.
	top := d.Blocks[len(d.Blocks)-1]
	for _, b := range d.Blocks {
		if b.Parent < 0 {
			top = b
		}
	}

	if it := top.Items[4]; it.Name != "m" || it.Cols != nil {
		t.Errorf("subquery item = %+v", it)
	}
}

func TestIndexGroupAndOrder(t *testing.T) {
	t.Parallel()

	d := mustIndex(t, "SELECT x.k AS key, DATE_TRUNC(d, MONTH) AS mo, SUM(v) AS s FROM (SELECT k, d, v FROM p.d.t) x "+
		"GROUP BY 1, mo HAVING s > 10 AND COUNT(*) >= 2 ORDER BY s DESC, key LIMIT 10")

	g := d.Groups[0]
	if d.Text(g.Span) != "GROUP BY 1, mo" || len(g.Items) != 2 || !slices.Equal(g.Items[0], []string{"k"}) || !slices.Equal(g.Items[1], []string{"d"}) {
		t.Errorf("group = %+v", g)
	}

	o := d.Orders[0]
	if d.Text(o.Span) != "ORDER BY s DESC, key" || !slices.Equal(o.Dir, []bool{true, false}) || !o.Top || o.Block < 0 {
		t.Errorf("order = %+v", o)
	}

	if l := d.Limits[0]; d.Text(l.Span) != "LIMIT 10" || l.Lit != "10" || !l.Top {
		t.Errorf("limit = %+v", l)
	}

	if len(d.Preds) != 2 || d.Preds[0].Op != OpGt || d.Preds[1].Op != OpGe || d.Preds[1].Clause != InHaving {
		t.Errorf("having preds = %+v", d.Preds)
	}

	for _, r := range d.Refs {
		if r.Clause == InHaving && r.Col == "s" && !r.Alias {
			t.Errorf("HAVING s is a select-list name: %+v", r)
		}

		if r.Col == "month" {
			t.Errorf("MONTH is a date part, not a column: %+v", r)
		}
	}
}

func TestIndexPredicates(t *testing.T) {
	t.Parallel()

	d := mustIndex(t, "SELECT SAFE_CAST(a AS STRING), CAST(a AS STRING) FROM p.d.t WHERE 5 < b AND NOT c LIKE 'x%' AND c IS NULL AND d IS NOT NULL "+
		"AND e BETWEEN 1 AND 2.0 AND f IN (1, 0x2) AND g <> DATE '2026-01-01' AND h = -3 AND STARTS_WITH(i, 'q') AND j = k AND flag")

	if len(d.Calls) != 2 || d.Calls[0].Name != "SAFE_CAST" || !d.Calls[0].Safe || !slices.Equal(d.Calls[0].Args, []string{"a"}) || d.Calls[1].Name != "STARTS_WITH" {
		t.Errorf("cast calls = %+v", d.Calls)
	}

	want := []struct {
		op   Op
		lits []string
	}{
		{OpGt, []string{"5"}},
		{OpOther, nil},
		{OpIsNull, nil},
		{OpIsNotNull, nil},
		{OpBetween, []string{"1", "2"}},
		{OpIn, []string{"1", "2"}},
		{OpNe, []string{"2026-01-01"}},
		{OpEq, []string{"-3"}},
		{OpCall, nil},
		{OpEq, nil},
		{OpBool, nil},
	}

	if len(d.Preds) != len(want) {
		t.Fatalf("preds = %d, want %d", len(d.Preds), len(want))
	}

	for i, w := range want {
		p := d.Preds[i]
		if p.Op != w.op || !slices.Equal(p.Lits, w.lits) {
			t.Errorf("pred %q = op %v lits %q, want %v %q", d.Text(p.Span), p.Op, p.Lits, w.op, w.lits)
		}
	}

	if p := d.Preds[9]; !slices.Equal(p.Cols, []string{"j", "k"}) {
		t.Errorf("j = k cols = %q", p.Cols)
	}
}

func TestIndexAnalytic(t *testing.T) {
	t.Parallel()

	d := mustIndex(t, "SELECT ROW_NUMBER() OVER (PARTITION BY corpus ORDER BY word_count DESC) AS rk, "+
		"SUM(x) OVER (ORDER BY y) AS run FROM t QUALIFY rk < 3")

	c := d.Calls[0]
	if d.Text(c.Span) != "ROW_NUMBER() OVER (PARTITION BY corpus ORDER BY word_count DESC)" || c.Agg || c.Window == nil {
		t.Fatalf("analytic = %+v %q", c, d.Text(c.Span))
	}

	if w := c.Window; w.PartN != 1 || !slices.Equal(w.OrderDir, []bool{true}) || !slices.Equal(w.PartArgs[0], []string{"corpus"}) || !slices.Equal(w.OrderArgs[0], []string{"word_count"}) {
		t.Errorf("window = %+v", w)
	}

	if s := d.Calls[1]; s.Agg || s.Window == nil || d.Blocks[0].HasAgg {
		t.Errorf("SUM OVER is analytic, not an aggregate: %+v", s)
	}
}

func TestIndexPipe(t *testing.T) {
	t.Parallel()

	d := mustIndex(t, "FROM `p.d.t` AS s |> WHERE s.x > 3 |> AGGREGATE SUM(y) AS sy GROUP BY z |> ORDER BY sy DESC |> LIMIT 5")

	if len(d.Blocks) != 1 || !d.Blocks[0].Pipe {
		t.Fatalf("blocks = %+v", d.Blocks)
	}

	if len(d.Sources) != 1 || d.Text(d.Sources[0].Span) != "`p.d.t`" {
		t.Errorf("sources = %+v", d.Sources)
	}

	if len(d.Calls) != 1 || d.Calls[0].Name != "SUM" || len(d.Groups) != 1 || len(d.Orders) != 1 || len(d.Limits) != 1 || len(d.Preds) != 1 {
		t.Errorf("pipe parts: calls %d groups %d orders %d limits %d preds %d", len(d.Calls), len(d.Groups), len(d.Orders), len(d.Limits), len(d.Preds))
	}
}

func TestIndexStatements(t *testing.T) {
	t.Parallel()

	d := mustIndex(t, "MERGE p.d.x T USING p.d.t S ON T.k = S.k WHEN MATCHED THEN UPDATE SET v = S.v")
	if strings.Join(d.Target.Path, ".") != "p.d.x" || len(d.Joins) != 1 || d.Joins[0].Pairs[0] != [2]string{"k", "k"} {
		t.Errorf("merge = target %q joins %+v", d.Target.Path, d.Joins)
	}

	if len(d.Sources) != 2 || d.Sources[0].Alias != "T" || d.Sources[1].Alias != "S" {
		t.Errorf("merge sources = %+v", d.Sources)
	}

	d = mustIndex(t, "INSERT INTO p.d.x (a, b) SELECT a, b FROM p.d.t")
	if strings.Join(d.Target.Path, ".") != "p.d.x" || len(d.Sources) != 1 {
		t.Errorf("insert = target %q sources %+v", d.Target.Path, d.Sources)
	}
}

func TestIndexErrors(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		sql  string
		want error
	}{
		{"SELECT 1; SELECT 2", ErrNotOne},
		{"", ErrNotOne},
		{"SELEC 1", ErrParse},
		{strings.Repeat(" ", MaxSQLBytes+1), ErrTooLarge},
	} {
		if _, err := Index(c.sql); !errors.Is(err, c.want) {
			t.Errorf("Index(%.20q) = %v, want %v", c.sql, err, c.want)
		}
	}
}
