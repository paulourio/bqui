package app

import (
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// sqlRow returns the "SQL" detail of JobSections for a query job.
func sqlRow(t *testing.T, sql string) Detail {
	t.Helper()

	j := &bigquery.Job{
		JobReference:  &bigquery.JobReference{ProjectId: "p", JobId: "j", Location: "US"},
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: sql}},
	}

	for _, s := range testFmt.JobSections(j) {
		for _, r := range s.Rows {
			if r.Key == "SQL" {
				return r
			}
		}
	}

	t.Fatal("no SQL row")

	return Detail{}
}

func TestJobSectionsSQLBound(t *testing.T) {
	// Over the cap: cut, as written, with the note.
	big := strings.Repeat("select 1 as x;\n", MaxShownSQLBytes/15*16)

	r := sqlRow(t, big)
	if len(r.Value) > MaxShownSQLBytes+200 || !strings.Contains(r.Value, "more not shown (Copy SQL or Open in Editor") {
		t.Errorf("over the cap: %d bytes, note %v", len(r.Value), strings.Contains(r.Value, "more not shown"))
	}

	if !strings.HasPrefix(r.Value, "select 1 as x;") {
		t.Errorf("over the cap: wrong start: %.40q", r.Value)
	}

	if len(r.SQL) == 0 || joinSpans(r.SQL) != r.Value {
		t.Errorf("over the cap: spans do not cover the shown text")
	}

	if r.Body == nil || r.Body.Text != strings.TrimSpace(big) || r.Body.Owner != "j" || r.Body.Expr {
		t.Errorf("over the cap: body is not the whole SQL")
	}

	// Control under both caps: as written, no note.
	small := strings.Repeat("select 1 as x;\n", MaxShownSQLLines-1)

	r = sqlRow(t, small)
	if r.Value != strings.TrimSpace(small) {
		t.Errorf("under the cap: not the SQL as written (%.40q)", r.Value)
	}

	if len(r.SQL) < 2 || joinSpans(r.SQL) != r.Value {
		t.Errorf("under the cap: %d spans", len(r.SQL))
	}
}

func TestShownSQLLineBound(t *testing.T) {
	line := func(i int) string { return "'" + strings.Repeat("x", i%7) + "'," }
	lines := func(n int, eol string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = line(i)
		}

		return strings.Join(parts, eol)
	}

	// Control at the cap: as written.
	at := lines(MaxShownSQLLines, "\n")
	if got := ShownSQL(at); got != at {
		t.Errorf("at the line cap: changed (%d bytes)", len(got))
	}

	// One line over: the first MaxShownSQLLines lines and a note naming
	// the line left out.
	over := lines(MaxShownSQLLines+1, "\n")
	got := ShownSQL(over)

	want := at + "\n-- … 1 line (" + Bytes(int64(len(line(MaxShownSQLLines)))) + ")" + sqlNote
	if got != want {
		t.Errorf("one line over: %q", got[max(0, len(got)-100):])
	}

	// Many short lines, far under the byte cap: cut by lines.
	many := lines(50_000, "\n")
	if got := ShownSQL(many); strings.Count(got, "\n") != MaxShownSQLLines || !strings.Contains(got, "-- … 48,000 lines (") {
		t.Errorf("50,000 lines: %d lines shown, ends %q", strings.Count(got, "\n")+1, got[len(got)-90:])
	}

	// CR LF lines: no CR left before the note.
	crlf := lines(MaxShownSQLLines+10, "\r\n")
	if got := ShownSQL(crlf); strings.Contains(got, "\r\n-- …") || strings.Count(got, "\n") != MaxShownSQLLines {
		t.Errorf("CR LF: %q", got[len(got)-90:])
	}

	// Long lines reach the byte cap first: the byte note, as before.
	long := strings.Repeat(strings.Repeat("a", 200)+"\n", MaxShownSQLLines+5)
	if got := ShownSQL(long); len(got) > MaxShownSQLBytes+200 || strings.Contains(got, " lines (") {
		t.Errorf("long lines: %d bytes, line note %v", len(got), strings.Contains(got, " lines ("))
	}
}

func TestSQLTipBound(t *testing.T) {
	lines := func(n int, eol string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = "select 1"
		}

		return strings.Join(parts, eol)
	}

	// Control under both caps: as written.
	if at := lines(MaxTipSQLLines, "\n"); SQLTip(at) != at {
		t.Errorf("at the line cap: changed")
	}

	// One line over: the first MaxTipSQLLines lines and a note.
	if got := SQLTip(lines(MaxTipSQLLines+1, "\n")); got != lines(MaxTipSQLLines, "\n")+"\n… 8 B more (Copy SQL gives all of it)" {
		t.Errorf("one line over: %q", got[len(got)-60:])
	}

	// One long line: cut at the byte cap, on a rune boundary.
	long := strings.Repeat("a", MaxTipSQLBytes-1) + "€" + strings.Repeat("b", 100)
	if got := SQLTip(long); !strings.HasPrefix(got, long[:MaxTipSQLBytes-1]+"\n… ") || !strings.HasSuffix(got, "(Copy SQL gives all of it)") {
		t.Errorf("long line: %q", got[MaxTipSQLBytes-10:])
	}

	// CR LF lines: no CR before the note.
	if got := SQLTip(lines(MaxTipSQLLines+3, "\r\n")); strings.Contains(got, "\r\n…") || strings.Count(got, "\n") != MaxTipSQLLines {
		t.Errorf("CR LF: %q", got[len(got)-60:])
	}
}

func TestShownSQLBound(t *testing.T) {
	at := "select " + strings.Repeat("a", MaxShownSQLBytes-len("select "))
	if got := ShownSQL(at); got != at {
		t.Errorf("at the cap: cut to %d bytes", len(got))
	}

	over := at + "b"
	got := ShownSQL(over)

	if !strings.HasPrefix(got, at) || !strings.HasSuffix(got, "-- … 1 B more not shown (Copy SQL or Open in Editor gives all of it)") {
		t.Errorf("over the cap: %q", got[len(got)-80:])
	}

	// A rune across the cap is left out whole.
	rune3 := at[:MaxShownSQLBytes-1] + "€"
	if got := ShownSQL(rune3); !strings.HasPrefix(got, at[:MaxShownSQLBytes-1]+"\n-- … 3 B more") {
		t.Errorf("rune across the cap: %q", got[MaxShownSQLBytes-10:MaxShownSQLBytes+20])
	}
}
