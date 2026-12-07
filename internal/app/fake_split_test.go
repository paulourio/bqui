package app

import (
	"slices"
	"strings"
	"testing"
)

// The fake splits a script at the semicolons that end statements, on one
// line too, and not at those inside strings, quoted identifiers or
// comments; one statement is not a script.
func TestFakeScriptSplit(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{"CREATE TEMP TABLE a AS SELECT 1 AS x; SELECT x FROM a LIMIT 1;", []string{"CREATE TEMP TABLE a AS SELECT 1 AS x", "SELECT x FROM a LIMIT 1"}},
		{"SELECT 'a;b' AS s; SELECT \"c;d\" AS t", []string{"SELECT 'a;b' AS s", "SELECT \"c;d\" AS t"}},
		{"SELECT 'it\\'s;' AS s; SELECT 2", []string{"SELECT 'it\\'s;' AS s", "SELECT 2"}},
		{"SELECT '''x;\ny''' AS s; SELECT 2", []string{"SELECT '''x;\ny''' AS s", "SELECT 2"}},
		{"SELECT 1 AS `a;b`; SELECT 2", []string{"SELECT 1 AS `a;b`", "SELECT 2"}},
		{"SELECT 1 -- one; two\n; SELECT 2", []string{"SELECT 1 -- one; two", "SELECT 2"}},
		{"SELECT 1 /* a; b */; # c; d\nSELECT 2", []string{"SELECT 1 /* a; b */", "# c; d\nSELECT 2"}},
		{"SELECT 1;\nSELECT 2;\n", []string{"SELECT 1", "SELECT 2"}},
	}

	for _, c := range cases {
		var got []string
		for _, st := range fakeScriptStatements(c.sql) {
			got = append(got, st.sql)
		}

		if !slices.Equal(got, c.want) {
			t.Errorf("%q split as %q, want %q", c.sql, got, c.want)
		}
	}

	// Controls: one statement, its semicolons all quoted or commented.
	for _, sql := range []string{"SELECT 'a;b'", "SELECT 1; -- no second", "SELECT 1 /* ; */ AS x;", "SELECT 'unclosed;"} {
		if st := fakeScriptStatements(sql); st != nil {
			t.Errorf("%q split into %d statements", sql, len(st))
		}
	}

	// The second statement on the line starts at its column.
	st := fakeScriptStatements(cases[0].sql)
	if col := strings.Index(cases[0].sql, "SELECT x") + 1; st[1].pos != (SQLPos{Line: 1, Column: col}) {
		t.Errorf("second statement at %v, want 1:%d", st[1].pos, col)
	}
}
