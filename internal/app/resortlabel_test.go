package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func TestResortLabel(t *testing.T) {
	cases := map[string]string{
		ResortSQL(bq.JobRef{Project: "example.com:p", Location: "EU", JobID: "j1"}, resortTable("1"), resortTotal, false): "Re-sort of j1 by total ▲",
		"-- bqui: re-sort of job p:US.j by total":                  "", // truncated (control)
		"-- bqui: something else\nSELECT 1":                        "", // a user's comment
		"SELECT 1":                                                 "",
		"-- bqui: re-sort of job p:US.j by a.b SIDEWAYS\nSELECT 1": "",
		"-- bqui: re-sort of job p:US.j by my col DESC\nSELECT 1":  "Re-sort of j by my col ▼", // flexible column names
		"-- bqui: re-sort of job p:US.j by DESC\nSELECT 1":         "",
	}

	for sql, want := range cases {
		if got, ok := ResortLabel(sql); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", sql, got, ok, want)
		}
	}
}

// TestResortSummaries: History and Runs show a server sort's job by its
// label, not its SQL; other queries keep their one-line summary.
func TestResortSummaries(t *testing.T) {
	sql := ResortSQL(bq.JobRef{Project: "p", Location: "US", JobID: "job_1"}, resortTable("1"), resortTotal, true)

	if got := (JobRow{SQL: sql}).Summary(); got != "Re-sort of job_1 by total ▼" {
		t.Errorf("Summary %q", got)
	}

	if got := SummaryPrefix(sql, 200); got != "Re-sort of job_1 by total ▼" {
		t.Errorf("SummaryPrefix %q", got)
	}

	if got := SummaryPrefix(sql, 12); got != "Re-sort of j" {
		t.Errorf("cut SummaryPrefix %q", got)
	}

	// Control: a user query keeps its SQL.
	if got := (JobRow{SQL: "SELECT\n  1"}).Summary(); got != "SELECT 1" {
		t.Errorf("plain Summary %q", got)
	}
}

// TestLatestQueryRun skips server sorts' jobs: they are listed with the
// query they re-sort but are not its runs.
func TestLatestQueryRun(t *testing.T) {
	resort := store.Run{JobID: "sort", SQL: ResortSQL(resortJob, resortTable("1"), resortTotal, true)}
	query := store.Run{JobID: "query", SQL: "SELECT 1"}

	if got, ok := LatestQueryRun([]store.Run{resort, query}); !ok || got.JobID != "query" {
		t.Errorf("got %+v %v, want the query's run", got, ok)
	}

	if _, ok := LatestQueryRun([]store.Run{resort}); ok {
		t.Error("only a sort job: offered it")
	}

	if got, _ := LatestQueryRun([]store.Run{query, resort}); got.JobID != "query" {
		t.Errorf("control: newest is the query's run, got %+v", got)
	}
}
