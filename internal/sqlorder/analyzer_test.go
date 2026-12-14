package sqlorder

import (
	"errors"
	"strings"
	"testing"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlast"
)

// TestPlanResultAnalyzes: a server-side sort either writes SQL that
// GoogleSQL's analyzer accepts, or refuses with the error the sort UI
// shows ("Query not changed: …"). An ORDER BY on a name the result does
// not surely hold once (f0_, a name * may repeat, a column * EXCEPT
// drops) falls back to the column's position.
func TestPlanResultAnalyzes(t *testing.T) {
	a := newTestAnalyzer(t)

	cases := []struct {
		name    string
		sql     string
		path    []string
		ordinal int
		want    string // the edited SQL; "" expects a refusal
	}{
		{"unnamed beside star", "SELECT COUNT(*), * FROM t GROUP BY ALL", p("f0_"), 1, "SELECT COUNT(*), * FROM t GROUP BY ALL ORDER BY 1 DESC"},
		{"unnamed after star", "SELECT *, a + 1 FROM t", p("f0_"), 7, "SELECT *, a + 1 FROM t ORDER BY 7 DESC"},
		{"pipe extend unnamed", "FROM t |> EXTEND a + 1", p("f0_"), 7, "FROM t |> EXTEND a + 1 |> ORDER BY 7 DESC"},
		{"parenthesized join star", "SELECT * FROM (a JOIN b ON a.k = b.k)", p("id"), 1, "SELECT * FROM (a JOIN b ON a.k = b.k) ORDER BY 1 DESC"},
		{"pipe select star over join", "FROM a JOIN b ON a.k = b.k |> SELECT *", p("id"), 1, "FROM a JOIN b ON a.k = b.k |> SELECT * |> ORDER BY 1 DESC"},
		{"star plus duplicate alias", "SELECT *, 99 AS id FROM t", p("id"), 7, "SELECT *, 99 AS id FROM t ORDER BY 7 DESC"},
		{"star replace plus alias", "SELECT * REPLACE (1 AS x), 2 AS x FROM t", p("x"), 7, "SELECT * REPLACE (1 AS x), 2 AS x FROM t ORDER BY 7 DESC"},
		{"star except hides the name", "SELECT * EXCEPT (id) FROM t", p("id"), 1, "SELECT * EXCEPT (id) FROM t ORDER BY 1 DESC"},
		{"star except, alias takes the name", "SELECT * EXCEPT (id), 9 AS id FROM t", p("id"), 6, "SELECT * EXCEPT (id), 9 AS id FROM t ORDER BY id DESC"},
		{"select without from", "SELECT 1 AS a, 2 AS b", p("b"), 2, "SELECT 1 AS a, 2 AS b |> ORDER BY b DESC"},
		{"select without from, pipe order", "SELECT 1 AS a, 2 AS b |> ORDER BY a", p("b"), 2, "SELECT 1 AS a, 2 AS b |> ORDER BY b DESC, a"},
		{"select as struct", "SELECT AS STRUCT 1 AS u, 2 AS v FROM t", p("v"), 2, "SELECT AS STRUCT 1 AS u, 2 AS v FROM t ORDER BY v DESC"},
		{"dotted quoted name", "SELECT `a.b`, id FROM t", p("a", "b"), 1, "SELECT `a.b`, id FROM t ORDER BY `a.b` DESC"},
		{"plain star stays by name", "SELECT * FROM t", p("b"), 3, "SELECT * FROM t ORDER BY b DESC"},
		{"unique alias stays by name", "SELECT a, b AS total FROM t", p("total"), 2, "SELECT a, b AS total FROM t ORDER BY total DESC"},

		// Without the position, the same queries refuse.
		{"unnamed without position", "SELECT *, a + 1 FROM t", p("f0_"), 0, ""},
		{"pipe extend unnamed without position", "FROM t |> EXTEND a + 1", p("f0_"), 0, ""},
		{"parenthesized join without position", "SELECT * FROM (a JOIN b ON a.k = b.k)", p("id"), 0, ""},
		{"pipe select star over join without position", "FROM a JOIN b ON a.k = b.k |> SELECT *", p("id"), 0, ""},
		{"pipe join without position", "FROM a |> JOIN b USING (k)", p("id"), 0, ""},
		{"star except without position", "SELECT * EXCEPT (id) FROM t", p("id"), 0, ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := a.analyze(c.sql); err != nil {
				t.Fatalf("the query itself does not analyze: %v", err)
			}

			edits, err := PlanAtOrdinal(c.sql, "", c.path, c.ordinal, true)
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
				t.Errorf("edited SQL does not analyze: %v\n%s", err, got)
			}
		})
	}
}

// TestExtendResultAnalyzes: a derived column's |> EXTEND and |> ORDER BY
// analyze when the inferred order names a range variable (dropped), a
// quoted dotted name, or a name that case-folds to more bytes.
func TestExtendResultAnalyzes(t *testing.T) {
	a := newTestAnalyzer(t)

	// The range variable o is out of scope after the appended pipe steps:
	// no order is inferred, and the grid's order is used instead.
	sql := "SELECT o.id, o.created_at, o.total FROM orders AS o ORDER BY DATE(o.created_at) DESC"
	if got := InferOrderBy(sql, []string{"id", "created_at", "total"}); got != "" {
		t.Errorf("InferOrderBy(range variable) = %q, want \"\"", got)
	}

	// Control: in a FROM query without SELECT step, o stays in scope.
	pipeSQL := "FROM orders AS o |> ORDER BY DATE(o.created_at) DESC"
	if got := InferOrderBy(pipeSQL, []string{"id", "created_at", "total"}); got != "DATE(o.created_at) DESC" {
		t.Errorf("InferOrderBy(pipe range variable) = %q", got)
	}

	// Control: an expression on output columns is kept.
	exprSQL := "SELECT o.id, o.created_at, o.total FROM orders AS o ORDER BY DATE(created_at) DESC"

	items, err := ParseOrderBy(InferOrderBy(exprSQL, []string{"id", "created_at", "total"}), []string{"id", "created_at", "total"})
	if err != nil {
		t.Fatal(err)
	}

	checkExtend(t, a, exprSQL, ExtendSpec{Kind: ExtendAccSum, ColPath: p("total"), Alias: "s", OrderBy: items})

	// A quoted dotted name stays one identifier, in the column and the
	// order.
	dotSQL := "SELECT `a.b`, id FROM t"

	dotItems, err := ParseOrderBy("a.b DESC", []string{"a.b", "id"})
	if err != nil {
		t.Fatal(err)
	}

	checkExtend(t, a, dotSQL, ExtendSpec{Kind: ExtendAccSum, ColPath: p("id"), Alias: "s", OrderBy: dotItems})
	checkExtend(t, a, dotSQL, ExtendSpec{Kind: ExtendAccSum, ColPath: p("a", "b"), Alias: "s", OrderBy: []OrderItem{OrderItemForPath(p("id"), false)}})

	// The Kelvin sign (U+212A, three bytes) folds to k (one byte): matched
	// by runes.
	for _, c := range []struct{ in, col, want string }{
		{"\u212a DESC", "k", "k DESC"},
		{"k DESC", "\u212a", "`\u212a` DESC"},
		{"\u212ax DESC", "k", ""},
	} {
		got, ok := quoteLazyOrderBy(c.in, []string{c.col})
		if (c.want != "") != ok || got != c.want {
			t.Errorf("quoteLazyOrderBy(%q, %q) = %q, %v; want %q", c.in, c.col, got, ok, c.want)
		}
	}
}

func checkExtend(t *testing.T, a testAnalyzer, sql string, spec ExtendSpec) {
	t.Helper()

	edits, err := PlanExtend(sql, spec)
	if err != nil {
		t.Errorf("PlanExtend(%q): %v", sql, err)

		return
	}

	if got := Apply(sql, edits); a.analyze(got) != nil {
		t.Errorf("edited SQL does not analyze: %v\n%s", a.analyze(got), got)
	}
}

// callerInputError reports an analyzer error that names a column or
// position the query does not return, or one of a type ORDER BY rejects.
func callerInputError(err error) bool {
	msg := err.Error()

	return strings.Contains(msg, "Unrecognized name: ") || strings.Contains(msg, "exceeds input table column count") ||
		strings.Contains(msg, "column number range") || strings.Contains(msg, "does not support expressions of type")
}

// FuzzPlanAnalyzes: a sort of SQL the analyzer accepts either refuses or
// writes SQL the analyzer accepts. The seeds are queries of each shape
// Plan edits.
func FuzzPlanAnalyzes(f *testing.F) {
	for _, s := range []struct {
		sql, col string
		ord      int
	}{
		{"SELECT a, b, c FROM t", "b", 2},
		{"SELECT a, b, c FROM t LIMIT 10 OFFSET 2", "b", 2},
		{"SELECT a, b, c FROM t -- trailing comment with ORDER BY fake", "b", 2},
		{"SELECT a, b, c FROM t /* ORDER BY a */ LIMIT 5", "b", 2},
		{"SELECT 'a; ORDER BY b' AS s, a, b FROM t", "b", 3},
		{"SELECT r'raw\\\\' AS s, r'it\\'s' AS s1, '''triple;''' AS s2, b'bytes' AS s3, a FROM t", "a", 5},
		{"SELECT a, b FROM t QUALIFY ROW_NUMBER() OVER (PARTITION BY a ORDER BY b) = 1", "a", 1},
		{"SELECT a, b FROM t QUALIFY ROW_NUMBER() OVER (PARTITION BY a ORDER BY b) = 1 LIMIT 5", "a", 1},
		{"WITH cte AS (SELECT a, b FROM t1) SELECT a, b FROM cte", "b", 2},
		{"SELECT a, b FROM t1 UNION ALL SELECT a, b FROM t2", "b", 2},
		{"(SELECT a, b FROM t1) UNION ALL (SELECT a, b FROM t2) LIMIT 10", "b", 2},
		{"FROM t |> SELECT a, b |> WHERE a > 0", "b", 2},
		{"FROM t |> SELECT a, b |> LIMIT 5", "b", 2},
		{"SELECT t.a AS b, t.b AS a FROM tbl AS t ORDER BY t.a", "a", 2},
		{"SELECT a, b FROM t ORDER BY 2 DESC, 1 ASC", "b", 2},
		{"SELECT * EXCEPT (c) FROM t", "b", 3},
		{"SELECT a AS `select`, b AS `order` FROM t", "order", 2},
		{"SELECT a,\r\n  b\r\nFROM t\r\nLIMIT 3", "b", 2},
		{"SELECT *, a + 1 FROM t", "f0_", 7},
		{"SELECT *, 99 AS id FROM t", "id", 7},
		{"FROM a JOIN b ON a.k = b.k |> SELECT *", "id", 1},
		{"SELECT 1 AS a, 2 AS b", "b", 2},
	} {
		f.Add(s.sql, s.col, s.ord, true)
		f.Add(s.sql, s.col, s.ord, false)
	}

	a := newTestAnalyzer(f)

	f.Fuzz(func(t *testing.T, sql, col string, ord int, desc bool) {
		if len(sql) > 4096 || col == "" || ord < 0 || a.analyze(sql) != nil {
			return
		}

		edits, err := PlanAtOrdinal(sql, "", []string{col}, ord, desc)
		if err != nil {
			return
		}

		// The fuzzer invents columns and positions the result lacks; the
		// grid only passes ones it shows.
		after := Apply(sql, edits)
		if err := a.analyze(after); err != nil && !callerInputError(err) {
			t.Fatalf("edited SQL does not analyze: %v\nbefore: %s\nafter:  %s", err, sql, after)
		}

		var stmts int
		if err := sqlast.ParseScript(after, func(s []googlesql.ASTNode) { stmts = len(s) }); err != nil || stmts != 1 {
			t.Fatalf("edit changed the statement count (%d, %v): %s", stmts, err, after)
		}
	})
}

// TestPlanKeepsOrderByComments: a sort that rewrites an ORDER BY keeps
// every comment between its keys, and a comment moves with the key it
// follows: the text between a key and its comma, and a line comment on
// the same line after that comma. Other text between keys (line breaks,
// indentation, comments on their own line) stays in its place in the
// list. The result analyzes.
func TestPlanKeepsOrderByComments(t *testing.T) {
	a := newTestAnalyzer(t)

	const head = "SELECT a, b, c\nFROM t\nORDER BY\n  "

	cases := []struct {
		name, sql string
		path      []string
		want      string
	}{
		{
			"line comment after a key's comma", head + "a, -- keep this comment\n  b", p("b"),
			head + "b DESC,\n  a -- keep this comment",
		},
		{
			"line comments after both keys' commas", head + "a, -- about a\n  b, -- about b\n  c", p("b"),
			head + "b DESC, -- about b\n  a, -- about a\n  c",
		},
		{
			"comment before the clicked key's comma", "SELECT a, b, c FROM t ORDER BY a, b -- why b\n, c", p("b"),
			"SELECT a, b, c FROM t ORDER BY b DESC -- why b\n, a, c",
		},
		{
			"comment after another key", head + "a, -- about a\n  b,\n  c", p("c"),
			head + "c DESC,\n  a, -- about a\n  b",
		},
		{
			"line comment moved before a gap without a line break", head + "a, -- about a\n  b, c", p("c"),
			head + "c DESC,\n  a, -- about a\n b",
		},
		{
			"comment after the last key", "SELECT a, b FROM t ORDER BY a, b -- last\n", p("a"),
			"SELECT a, b FROM t ORDER BY a DESC, b -- last\n",
		},
		{
			"comment after the clicked first key", head + "a -- about a\n  , b", p("a"),
			head + "a DESC -- about a\n  , b",
		},
		{
			"hash comment", head + "a, # about a\n  b", p("b"),
			head + "b DESC,\n  a # about a",
		},
		{
			"block comments", "SELECT a, b, c FROM t ORDER BY a /* one */, b, /* two */ c", p("b"),
			"SELECT a, b, c FROM t ORDER BY b DESC, a /* one */, /* two */ c",
		},
		{
			"duplicate key keeps both comments", "SELECT a, b FROM t ORDER BY a /*1*/, b /*2*/, a", p("a"),
			"SELECT a, b FROM t ORDER BY a DESC /*1*/, b /*2*/",
		},
		{
			"comment with a comma stays in place", "SELECT a, b, c FROM t ORDER BY a, /* x, y */ b, c", p("c"),
			"SELECT a, b, c FROM t ORDER BY c DESC, /* x, y */ a, b",
		},
		{
			"key with COLLATE", "SELECT id, va FROM a ORDER BY id, -- note\n  va COLLATE 'und:ci'", p("va"),
			"SELECT id, va FROM a ORDER BY va COLLATE 'und:ci' DESC,\n  id -- note",
		},
		{
			"new key", head + "a, -- x\n  b", p("c"),
			head + "c DESC, a, -- x\n  b",
		},
		{
			"pipe ORDER BY", "FROM t\n|> ORDER BY a, -- x\n  b", p("b"),
			"FROM t\n|> ORDER BY b DESC,\n  a -- x",
		},
		{
			"line comment ends before text after the list", "FROM t\n|> ORDER BY a, -- x\n  b /* end */", p("b"),
			"FROM t\n|> ORDER BY b DESC,\n  a -- x\n /* end */",
		},
		{
			"leading commas keep their layout", head + "a\n  , b\n  , c", p("c"),
			head + "c DESC\n  , a\n  , b",
		},
		{
			"line comment ends before a semicolon after a quoted /*", "FROM t |> ORDER BY IF(a = 1, '/*', 'x'), -- note\n b;", p("b"),
			"FROM t |> ORDER BY b DESC,\n IF(a = 1, '/*', 'x') -- note\n;",
		},
		{
			"line comment ends before a block comment after a quoted /*", "FROM t |> ORDER BY IF(a = 1, '/*', 'x'), -- note\n b /* end */", p("b"),
			"FROM t |> ORDER BY b DESC,\n IF(a = 1, '/*', 'x') -- note\n /* end */",
		},
		// Control: the same without the quoted /*.
		{
			"line comment ends before a semicolon", "FROM t |> ORDER BY IF(a = 1, 'y', 'x'), -- note\n b;", p("b"),
			"FROM t |> ORDER BY b DESC,\n IF(a = 1, 'y', 'x') -- note\n;",
		},
		{"form feed", "SELECT a, b FROM t ORDER BY a,\fb", p("b"), "SELECT a, b FROM t ORDER BY b DESC,\fa"},
		{"vertical tab", "SELECT a, b FROM t ORDER BY a,\vb", p("b"), "SELECT a, b FROM t ORDER BY b DESC,\va"},
		{"multi-line keys keep their lines", head + "a,\n  b,\n  c", p("c"), head + "c DESC,\n  a,\n  b"},
		// Control: a one-line clause without comments, as before.
		{"no comments", "SELECT a, b, c FROM t ORDER BY a, b, c", p("b"), "SELECT a, b, c FROM t ORDER BY b DESC, a, c"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			edits, err := Plan(c.sql, c.path, true)
			if err != nil {
				t.Fatalf("refused: %v", err)
			}

			got := Apply(c.sql, edits)
			if got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}

			if err := a.analyze(got); err != nil {
				t.Errorf("edited SQL does not analyze: %v\n%s", err, got)
			}
		})
	}
}

// TestCommaAt: the text between two ORDER BY keys splits only when it
// is blanks (every GoogleSQL whitespace), comments and one comma; any
// other text refuses the rewrite.
func TestCommaAt(t *testing.T) {
	for sep, want := range map[string]int{
		", ":                   0,
		"\f,\v":                1,
		" ,\b":                 2,
		" /* a, b */ , -- c\n": 12,
		" # x\r,":              5,
		") ,":                  -1, // text
		" x, ":                 -1,
		",,":                   -1, // two commas
		" ":                    -1, // none
		", /* open":            -1,
		", -- no line end":     -1,
	} {
		if got := commaAt(sep); got != want {
			t.Errorf("commaAt(%q) = %d, want %d", sep, got, want)
		}
	}
}
