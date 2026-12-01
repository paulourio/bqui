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

	// Control under the cap: as written, no note.
	small := strings.Repeat("select 1 as x;\n", (MaxShownSQLBytes-100)/15)

	r = sqlRow(t, small)
	if r.Value != strings.TrimSpace(small) {
		t.Errorf("under the cap: not the SQL as written (%.40q)", r.Value)
	}

	if len(r.SQL) < 2 || joinSpans(r.SQL) != r.Value {
		t.Errorf("under the cap: %d spans", len(r.SQL))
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
