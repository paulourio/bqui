package app

import (
	"errors"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// TestCanOpenResultsWindow: only a run that finished successfully, with
// its rows (user decision 2026-12-01), its statement summary or its
// script's listing (2026-12-06), opens in a results window. The refused
// cases carry a grid, so they are refused for their state.
func TestCanOpenResultsWindow(t *testing.T) {
	g := results.NewGrid(results.FieldsFromREST(FakeOrdersSchema().Fields), &results.MemoryStore{})
	script := &bigquery.Job{Statistics: &bigquery.JobStatistics{NumChildJobs: 2}}

	cases := []struct {
		name string
		snap RunSnapshot
		want bool
	}{
		{"running", RunSnapshot{Kind: RunKindQuery, State: RunRunning}, false},
		{"first window streaming", RunSnapshot{Kind: RunKindQuery, State: RunFetching, Grid: g}, false},
		{"failed with rows", RunSnapshot{Kind: RunKindQuery, State: RunFailed, Grid: g, Err: errors.New("x")}, false},
		{"cancelled with rows", RunSnapshot{Kind: RunKindQuery, State: RunCancelled, Grid: g}, false},
		{"done without rows or summary", RunSnapshot{Kind: RunKindQuery, State: RunDone}, false},
		{"DDL done: its summary", RunSnapshot{Kind: RunKindJob, State: RunDone, Summary: &StatementSummary{Line: "Created table"}}, true},
		{"DDL failed", RunSnapshot{Kind: RunKindJob, State: RunFailed, Summary: &StatementSummary{}}, false},
		{"script done: its listing", RunSnapshot{Kind: RunKindQuery, State: RunDone, JobDetails: script}, true},
		{"script running", RunSnapshot{Kind: RunKindQuery, State: RunRunning, JobDetails: script}, false},
		{"done", RunSnapshot{Kind: RunKindQuery, State: RunDone, Grid: g}, true},
		{"done, more on demand", RunSnapshot{Kind: RunKindQuery, State: RunDone, Grid: g, More: true}, true},
		{"done, loading more", RunSnapshot{Kind: RunKindQuery, State: RunDone, Grid: g, More: true, LoadingMore: true}, true},
		{"done, load more failed", RunSnapshot{Kind: RunKindQuery, State: RunDone, Grid: g, FetchErr: errors.New("x")}, true},
		{"preview done", RunSnapshot{Kind: RunKindPreview, State: RunDone, Grid: g}, true},
		{"reopened job done", RunSnapshot{Kind: RunKindJob, State: RunDone, Grid: g}, true},
	}

	for _, c := range cases {
		if got := CanOpenResultsWindow(c.snap); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestResultsHeaderOf(t *testing.T) {
	tbl := bq.TableRef{Project: "p", Dataset: "d", Table: "t"}

	cases := []struct {
		name string
		snap RunSnapshot
		want ResultsHeader
	}{
		{
			"job",
			RunSnapshot{Kind: RunKindQuery, State: RunDone, Job: &bq.JobRef{Project: "p", JobID: "job_1"}},
			ResultsHeader{"Job ID", "job_1", true},
		},
		{
			"reopened job",
			RunSnapshot{Kind: RunKindJob, State: RunFetching, Job: &bq.JobRef{JobID: "job_2"}},
			ResultsHeader{"Job ID", "job_2", true},
		},
		{
			"jobless",
			RunSnapshot{Kind: RunKindQuery, State: RunDone, Result: &bq.QueryResult{QueryID: "q_1"}},
			ResultsHeader{"Query ID", "q_1", true},
		},
		{
			"preview",
			RunSnapshot{Kind: RunKindPreview, State: RunDone, ResultTable: &tbl, Title: "Preview of x"},
			ResultsHeader{"Table", tbl.String(), true},
		},
		{
			"preview by title",
			RunSnapshot{Kind: RunKindPreview, State: RunRunning, Title: "Preview of p.d.v"},
			ResultsHeader{"Table", "p.d.v", true},
		},
		{
			"ddl without job",
			RunSnapshot{Kind: RunKindQuery, State: RunDone, Result: &bq.QueryResult{}},
			ResultsHeader{"Job ID", "none", false},
		},
		{
			"failed before a job",
			RunSnapshot{Kind: RunKindQuery, State: RunFailed, Err: errors.New("x")},
			ResultsHeader{"Job ID", "none", false},
		},
	}

	for _, c := range cases {
		if got := ResultsHeaderOf(c.snap); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestResultsWindowTitle(t *testing.T) {
	loc := time.FixedZone("x", 3600)
	started := time.Date(2026, 12, 1, 9, 5, 7, 0, loc)

	cases := []struct {
		name string
		now  time.Time
		in   string
		want string
	}{
		{"same day", started.Add(3 * time.Hour), "orders", "Results — orders · 09:05:07"},
		{"other day", started.Add(24 * time.Hour), "orders", "Results — orders · 2026-12-01 09:05:07"},
		{"unnamed", started, "  ", "Results — Untitled · 09:05:07"},
	}

	for _, c := range cases {
		if got := ResultsWindowTitle(c.in, started, c.now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestResultsWindowRoles classifies every command: a new command fails
// here until it is given a role.
func TestResultsWindowRoles(t *testing.T) {
	for _, c := range Commands {
		if _, ok := resultsWindowRoles[c.ID]; !ok {
			t.Errorf("command %s has no results-window role", c.ID)
		}
	}

	if len(resultsWindowRoles) != len(Commands)+1 { // + MenuExportResults
		t.Errorf("%d roles for %d commands and one submenu", len(resultsWindowRoles), len(Commands))
	}

	if ResultsWindowRole(MenuExportResults) != RoleNone || !GatedMenuID(MenuExportResults) || GatedMenuID("bqui.unknown") {
		t.Error("Export Results is not an editor-window submenu")
	}

	want := map[string]CommandRole{
		"bqui.run": RoleNone, "bqui.stop": RoleNone, "bqui.save": RoleNone, "bqui.openQuery1": RoleNone,
		"bqui.zoomIn": RoleResults, "bqui.actualSize": RoleResults,
		"bqui.settings": RoleApp, "bqui.newWindow": RoleApp,
		"bqui.unknown": RoleNone,
	}

	for id, role := range want {
		if got := ResultsWindowRole(id); got != role {
			t.Errorf("%s: role %d, want %d", id, got, role)
		}
	}
}
