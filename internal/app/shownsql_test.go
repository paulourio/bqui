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
	// Over the cap: cut, unformatted, with the note.
	big := strings.Repeat("select 1 as x;\n", MaxShownSQLBytes/15*16)

	r := sqlRow(t, big)
	if len(r.Value) > MaxShownSQLBytes+200 || !strings.Contains(r.Value, "more not shown") {
		t.Errorf("over the cap: %d bytes, note %v", len(r.Value), strings.Contains(r.Value, "more not shown"))
	}

	if !strings.HasPrefix(r.Value, "select 1 as x;") {
		t.Errorf("over the cap: formatted or wrong start: %.40q", r.Value)
	}

	if len(r.SQL) == 0 || joinSpans(r.SQL) != r.Value {
		t.Errorf("over the cap: spans do not cover the shown text")
	}

	// Control just under the cap: formatted, no note.
	small := strings.Repeat("select 1 as x;\n", (MaxShownSQLBytes-100)/15)

	r = sqlRow(t, small)
	if r.Value != FormatSQL(small) || strings.Contains(r.Value, "more not shown") {
		t.Errorf("under the cap: not the formatted SQL (%.40q)", r.Value)
	}

	if len(r.SQL) < 2 || joinSpans(r.SQL) != r.Value {
		t.Errorf("under the cap: %d spans", len(r.SQL))
	}
}
