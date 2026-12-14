package sqlmap

import (
	"fmt"
	"strings"
	"testing"
)

// show prints an expression back in a fixed form for comparisons.
func show(x *Expr) string {
	if x == nil {
		return "_"
	}

	switch x.Kind {
	case XVar:
		return fmt.Sprintf("$%d", x.Var)
	case XLit:
		return fmt.Sprintf("%q", x.Lit)
	case XTuple:
		return "{" + showList(x.Args) + "}"
	case XOpaque:
		return "?"
	case XCall:
		s := x.Name + "("
		if x.Distinct {
			s += "DISTINCT "
		}

		s += showList(x.Args)

		if x.Order != nil {
			s += " ORDER BY " + showOrder(x.Order)
		}

		if x.Limit != "" {
			s += " LIMIT " + x.Limit
		}

		s += ")"

		if x.Over != nil {
			s += " OVER(" + showList(x.Over.Part) + " | " + showOrder(x.Over.Order) + ")"
		}

		return s
	}

	return "!"
}

func showList(xs []*Expr) string {
	parts := make([]string, 0, len(xs))
	for _, x := range xs {
		parts = append(parts, show(x))
	}

	return strings.Join(parts, ", ")
}

func showOrder(items []OrderItem) string {
	parts := make([]string, 0, len(items))

	for _, it := range items {
		dir := " ASC"
		if it.Desc {
			dir = " DESC"
		}

		parts = append(parts, show(it.X)+dir)
	}

	return strings.Join(parts, ", ")
}

func TestParseExpr(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ in, want string }{
		{"$90", "$90"},
		{"if(equal($110, 1), $1, NULL)", `IF(EQUAL($110, "1"), $1, "NULL")`},
		{"SUM($91)", "SUM($91)"},
		{"SHARD_ARRAY_AGG($190 ORDER BY $192 ASC LIMIT 5)", "SHARD_ARRAY_AGG($190 ORDER BY $192 ASC LIMIT 5)"},
		{"ROOT_ARRAY_AGG($160 ORDER BY  ASC LIMIT 5)", "ROOT_ARRAY_AGG($160 ORDER BY _ ASC LIMIT 5)"},
		{"APPROX_QUANTILES_SHARD($111, 4)", `APPROX_QUANTILES_SHARD($111, "4")`},
		{"ROW_NUMBER() OVER (PARTITION BY $242 ORDER BY $241 DESC)", "ROW_NUMBER() OVER($242 | $241 DESC)"},
		{"ROW_NUMBER($254) OVER (PARTITION BY $262 ORDER BY $261 DESC)", "ROW_NUMBER($254) OVER($262 | $261 DESC)"},
		{"{ { $290 }, { $140 } }", "{{$290}, {$140}}"},
		{"less_or_equal($192, 5)", `LESS_OR_EQUAL($192, "5")`},
		{"greater($150, 30.0)", `GREATER($150, "30")`},
		{"equal($1, 'ham\\'let')", `EQUAL($1, "ham'let")`},
		{`equal($1, 'a\tb\rc\x41\u00e9\101')`, "EQUAL($1, \"a\\tb\\rcAéA\")"},
		{`equal($1, 'bad\z')`, "?"},
		{`equal($1, DATE "2026-01-01")`, `EQUAL($1, "2026-01-01")`},
		{"less($1, -3)", `LESS($1, "-3")`},
		{"COUNT(DISTINCT $4)", "COUNT(DISTINCT $4)"},
		{"SAFE.PARSE_DATE('%Y', $2)", `SAFE.PARSE_DATE("%Y", $2)`},
		{"SAFE_EXPR(CAST($3 AS STRING))", "SAFE_EXPR(CAST($3))"},
		{"CAST($3 AS ARRAY<STRUCT<a INT64, b STRING>>)", "CAST($3)"},
		{"CAST($3 AS NUMERIC(10, 2))", "CAST($3)"},
		{"CAST($3 AS )", "?"},
		{"ARRAY<...>", "?"},
		{"STRUCT<a INT64, b STRING>", "?"},
		{"if(equal($1, 1)", "?"},
		{"$1 $2", "?"},
		{"$1234567890", "?"},
		{"", "?"},
	} {
		if got := show(ParseExpr(c.in)); got != c.want {
			t.Errorf("ParseExpr(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestParseSortLimitJoin(t *testing.T) {
	t.Parallel()

	items, lim, ok := ParseSort("$232 ASC, $231 DESC")
	if !ok || showOrder(items) != "$232 ASC, $231 DESC" || lim != "" {
		t.Errorf("sort = %v %q %q", ok, showOrder(items), lim)
	}

	items, lim, ok = ParseSort("$30 DESC LIMIT 10")
	if !ok || showOrder(items) != "$30 DESC" || lim != "10" {
		t.Errorf("sort with limit = %v %q %q", ok, showOrder(items), lim)
	}

	if l, lok := ParseLimit("LIMIT 10 OFFSET 2"); !lok || l != "10" {
		t.Errorf("limit = %v %q", lok, l)
	}

	words, conds, ok := ParseJoin("INNER HASH JOIN EACH  WITH ALL  ON $302 = $353")
	if !ok || strings.Join(words, " ") != "INNER HASH" || len(conds) != 1 || show(conds[0].L) != "$302" || show(conds[0].R) != "$353" {
		t.Errorf("join = %v %q %+v", ok, words, conds)
	}

	words, conds, ok = ParseJoin("LEFT OUTER HASH JOIN EACH WITH EACH ON $1 = $2 AND less($3, $4)")
	if !ok || strings.Join(words, " ") != "LEFT OUTER HASH" || len(conds) != 2 || conds[1].R != nil || show(conds[1].L) != "LESS($3, $4)" {
		t.Errorf("outer join = %v %q %+v", ok, words, conds)
	}

	if _, conds, ok := ParseJoin("CROSS JOIN EACH WITH ALL"); !ok || conds != nil {
		t.Errorf("cross join = %v %+v", ok, conds)
	}

	// Captured forms: keys after commas, and a cross join without JOIN.
	if _, conds, ok := ParseJoin("INNER HASH JOIN ALL  WITH ALL  ON $30 = $1, $31 = $3"); !ok || len(conds) != 2 || show(conds[1].R) != "$3" {
		t.Errorf("comma keys = %v %+v", ok, conds)
	}

	if words, conds, ok := ParseJoin("CROSS ALL  WITH ALL "); !ok || conds != nil || words[0] != "CROSS" {
		t.Errorf("bare cross = %v %q %+v", ok, words, conds)
	}

	if _, _, ok := ParseJoin("$20 := $1, $21 := $10"); ok {
		t.Error("a definition list read as a join")
	}
}

// TestParseExprBounds crosses MaxExprDepth and MaxExprNodes with controls
// just under them.
func TestParseExprBounds(t *testing.T) {
	t.Parallel()

	deep := func(k int) string { return strings.Repeat("f(", k-1) + "$1" + strings.Repeat(")", k-1) }

	if x := ParseExpr(deep(MaxExprDepth)); x.Kind != XCall {
		t.Errorf("depth at the bound: %s", show(x))
	}

	if x := ParseExpr(deep(MaxExprDepth + 1)); x.Kind != XOpaque {
		t.Errorf("depth over the bound: %s", show(x))
	}

	wide := func(k int) string { return "f(" + strings.Repeat("$1, ", k-2) + "$1)" }

	if x := ParseExpr(wide(MaxExprNodes)); x.Kind != XCall || len(x.Args) != MaxExprNodes-1 {
		t.Errorf("nodes at the bound: kind %v", x.Kind)
	}

	if x := ParseExpr(wide(MaxExprNodes + 1)); x.Kind != XOpaque {
		t.Errorf("nodes over the bound: %s", show(x))
	}
}

func FuzzExpr(f *testing.F) {
	for _, s := range []string{
		"if(equal($110, 1), $1, NULL)", "ROOT_ARRAY_AGG($160 ORDER BY  ASC LIMIT 5)",
		"ROW_NUMBER() OVER (PARTITION BY $242 ORDER BY $241 DESC)", "{ { $290 }, { $140 } }",
		"INNER HASH JOIN EACH  WITH ALL  ON $302 = $353", "$232 ASC, $231 DESC", "ARRAY<...>",
	} {
		f.Add(s)
	}

	f.Fuzz(func(_ *testing.T, s string) {
		_ = ParseExpr(s)
		_, _, _ = ParseSort(s)
		_, _ = ParseLimit(s)
		_, _, _ = ParseJoin(s)
	})
}

// TestLeadingZeroDecimalAndMaxTimestamp: 010 is decimal 10 in GoogleSQL, so a filter on 8 does not box
// it; epochOf handles the largest TIMESTAMP.
func TestLeadingZeroDecimalAndMaxTimestamp(t *testing.T) {
	sql := "SELECT word FROM `" + shk + "` WHERE word_count = 010"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Filter8"}, []steps{{
		{"READ", "$1:word, $2:word_count", "FROM " + shk},
		{"FILTER", "equal($2, 8)"},
		{"WRITE", "$1", "TO __stage00_output"},
	}}))
	for _, line := range got {
		if strings.Contains(line, `"word_count = 010"`) {
			t.Errorf("FILTER equal($2, 8) drew false-positive box on decimal literal 010 (10):\n  %v", got)
		}
	}

	if ep := epochOf("9999-12-31 23:59:59"); ep != "253402300799" {
		t.Fatalf("epochOf(\"9999-12-31 23:59:59\") overflowed int64 UnixNano: got %q, want \"253402300799\"", ep)
	}
}
