package app

import (
	"errors"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

func TestSQLBodyRows(t *testing.T) {
	mv := &bigquery.Table{
		TableReference:   &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "mv"},
		Type:             "MATERIALIZED_VIEW",
		MaterializedView: &bigquery.MaterializedViewDefinition{Query: "\nselect day, count(*) as n from `p.d.events` group by day\n"},
	}

	r := detailRow(t, testFmt.TableSections(mv), "Materialized view", "Query")
	if r.Value != strings.TrimSpace(mv.MaterializedView.Query) || r.Body == nil || r.Body.Text != r.Value || r.Body.Owner != "p.d.mv" {
		t.Errorf("materialized view row = %+v body %+v", r, r.Body)
	}

	fn := fakeRoutine(t, "bigquery-public-data.persistent_udfs.azimuth_to_geog_point")

	r = detailRow(t, testFmt.RoutineSections(fn), "Definition", "Body")
	if r.Value != strings.TrimSpace(fn.DefinitionBody) || r.Body == nil || !r.Body.Expr ||
		r.Body.Owner != "bigquery-public-data.persistent_udfs.azimuth_to_geog_point" {
		t.Errorf("scalar function body = %+v", r.Body)
	}

	proc := &bigquery.Routine{
		RoutineReference: &bigquery.RoutineReference{ProjectId: "p", DatasetId: "d", RoutineId: "proc"},
		RoutineType:      "PROCEDURE",
		Language:         "sql",
		DefinitionBody:   "BEGIN SELECT 1; END",
	}
	if r := detailRow(t, testFmt.RoutineSections(proc), "Definition", "Body"); r.Body == nil || r.Body.Expr {
		t.Errorf("procedure body = %+v", r.Body)
	}

	js := fakeRoutine(t, "bigquery-public-data.persistent_udfs.bignumber_add")
	if r := detailRow(t, testFmt.RoutineSections(js), "Definition", "Body"); r.Body != nil {
		t.Errorf("JavaScript body has an SQL body: %+v", r.Body)
	}
}

func TestFormatBody(t *testing.T) {
	view := fakeTable(t, FakeProject+".analytics.v_active_users").View.Query

	out, err := FormatBody(SQLBody{Text: view}, nil)
	if err != nil || !strings.Contains(out, "MAX(event_ts)") || !strings.Contains(out, "\n  FROM `") {
		t.Errorf("view: %q, %v", out, err)
	}

	_, err = FormatBody(SQLBody{Text: "select from where ("}, nil)

	var fe *FormatError
	if !errors.Is(err, ErrCannotFormat) || !errors.As(err, &fe) || !strings.Contains(fe.Reason, "Syntax error") ||
		strings.Contains(fe.Reason, "\n") || strings.HasPrefix(fe.Reason, "Format:") {
		t.Errorf("unparseable: %v", err)
	}

	cases := []struct {
		name, in, want string
	}{
		{"expression", "a+b", "a + b"},
		{"comment kept", "-- note\na+b", "-- note\na + b"},
		// bqfmt aligns ELSE under THEN's value; the 7 SELECT columns go.
		{"case dedented", "case when x > 0 then x else -x end", "CASE\n  WHEN x > 0 THEN x\n             ELSE -x\nEND"},
	}

	for _, c := range cases {
		got, err := FormatBody(SQLBody{Text: c.in, Expr: true}, nil)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}

	// Controls: without Expr, an expression is not a script; JavaScript
	// never parses.
	if _, err := FormatBody(SQLBody{Text: "a+b"}, nil); !errors.Is(err, ErrCannotFormat) {
		t.Errorf("expression without Expr: %v", err)
	}

	if _, err := FormatBody(SQLBody{Text: "return a.plus(b);", Expr: true}, nil); !errors.Is(err, ErrCannotFormat) {
		t.Errorf("JavaScript: %v", err)
	}
}

// An expression body is formatted as a SELECT column and the SELECT taken
// back off. Text bqfmt keeps verbatim must not lose the 7 blanks, and a
// layout that is not one indented column is refused.
func TestFormatBodyExprRefused(t *testing.T) {
	multiLine := []string{
		"'''line1\n          indented''' || x",
		"r'''a\n        b'''",
		"case when x then '''a\n         b''' else y end",
		"/* c1\n          c2 */ a + b",
	}

	for _, in := range multiLine {
		out, err := FormatBody(SQLBody{Text: in, Expr: true}, nil)

		var fe *FormatError
		if !errors.As(err, &fe) || !strings.Contains(fe.Reason, "spans lines") {
			t.Errorf("%q: %q, %v; want refused", in, out, err)
		}
	}

	// bqfmt lays "x from t" out as a query ("SELECT x\n  FROM t"): its
	// second line lacks the 7 SELECT columns, so it is refused with the
	// body's own parse error.
	if out, err := FormatBody(SQLBody{Text: "x from t", Expr: true}, nil); !errors.Is(err, ErrCannotFormat) || strings.Contains(err.Error(), "spans lines") {
		t.Errorf("x from t: %q, %v; want bqfmt's parse error", out, err)
	}

	// Controls: a one-line literal and a line comment format.
	for in, want := range map[string]string{
		"'''a b''' || x":   "'''a b''' || x",
		"-- note\nx+1":     "-- note\nx + 1",
		"concat('a', 'b')": "CONCAT('a', 'b')",
	} {
		if got, err := FormatBody(SQLBody{Text: in, Expr: true}, nil); err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestFormatBodyBound(t *testing.T) {
	// "select 1 as x;\n" statements up to exactly the cap: it formats.
	unit := "select 1 as x;\n"
	at := strings.Repeat(unit, MaxFormatSQLBytes/len(unit))
	at += strings.Repeat(" ", MaxFormatSQLBytes-len(at))

	if out, err := FormatBody(SQLBody{Text: at}, nil); err != nil || !strings.HasPrefix(out, "SELECT") {
		t.Fatalf("at the cap: %.20q, %v", out, err)
	}

	// One byte over, and unparseable: refused without parsing.
	over := at + "("
	if _, err := FormatBody(SQLBody{Text: over}, nil); !errors.Is(err, ErrFormatTooLong) || !strings.Contains(err.Error(), "64 KiB") {
		t.Errorf("over the cap: %v", err)
	}
}

func TestFormattedDetail(t *testing.T) {
	d := sqlDetail("View query", "select 1", "p.d.v", false)

	f := FormattedDetail(d, "SELECT\n  1")
	if f.Value != "SELECT\n  1" || joinSpans(f.SQL) != f.Value || f.SQL[0].Kind != SQLKeyword || f.Body != d.Body {
		t.Errorf("formatted = %+v", f)
	}

	long := "SELECT\n  " + strings.Repeat("a", MaxShownSQLBytes)

	f = FormattedDetail(d, long)
	if !strings.Contains(f.Value, "more not shown") || joinSpans(f.SQL) != f.Value || len(f.Value) > MaxShownSQLBytes+200 {
		t.Errorf("long formatted text not cut: %d bytes", len(f.Value))
	}
}

// BenchmarkFormatBody64K formats 64 KiB of UNION ALL view SQL, the
// largest input Format SQL accepts.
func BenchmarkFormatBody64K(b *testing.B) {
	unit := "select user_id, max(event_ts) as last_seen from `p.d.events` group by user_id\nunion all\n"
	sql := strings.Repeat(unit, MaxFormatSQLBytes/len(unit))
	sql = strings.TrimSuffix(sql, "union all\n")

	for b.Loop() {
		if _, err := FormatBody(SQLBody{Text: sql}, nil); err != nil {
			b.Fatal(err)
		}
	}
}
