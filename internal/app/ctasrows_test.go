package app

import (
	"context"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// Which statements show the rows of a table they created: CTAS in its
// forms; not a plain CREATE TABLE, other DDL, DML or a query.
func TestShowsCreatedRowsDecision(t *testing.T) {
	cases := []struct {
		sql  string
		rows bool
	}{
		{"CREATE TABLE `bqui-demo.analytics.c1` AS SELECT 1 AS x", true},
		{"CREATE TEMP TABLE c2 AS SELECT 1 AS x", true},
		{"CREATE TEMPORARY TABLE c3 AS WITH w AS (SELECT 1 AS x) SELECT x FROM w", true},
		{"CREATE OR REPLACE TEMP TABLE c4 AS SELECT 1 AS x", true},
		{"CREATE TABLE c5 (x INT64)", false},
		{"INSERT INTO c5 SELECT 1", false},
		{"DROP TABLE c5", false},
		{"SELECT 1 AS x", false},
	}

	for _, c := range cases {
		f := &FakeBackend{}

		res, err := f.Query(context.Background(), bq.QueryRequest{SQL: c.sql})
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}

		sum := statementSummary(res, res.JobDetails)
		got := CreatedTable(sum, res.JobDetails) != nil

		if got != c.rows || (sum != nil && ShowsCreatedRows(sum.Statement) != c.rows) {
			t.Errorf("%s: statement %q, shows created rows %v, want %v", c.sql, res.Statement, got, c.rows)
		}
	}
}

// A CTAS run shows its summary alone, and so does reopening its job,
// until Load Rows (LoadCreatedRows) reads the created table over the
// Storage Read API or tabledata.list. After that, reopening the job reads
// them too; a Runner that never loaded them does not. A created table
// that is gone leaves the summary with the reason.
func TestRunnerCTASLoadsRowsOnDemand(t *testing.T) {
	for _, storage := range []bool{false, true} {
		rn, be := newCTASRunner(t, storage)
		be.noteCTAS(ctasTable, ctasSQL)

		started := rn.Start(bq.QueryRequest{SQL: ctasSQL})
		run := wait(t, started)
		before := wait(t, rn.OpenJob(*run.Job))

		for name, s := range map[string]RunSnapshot{"run": run, "reopened": before} {
			if s.State != RunDone || s.Grid != nil || s.ResultTable != nil || !CanLoadRows(s) ||
				s.Summary.Rows == nil || *s.Summary.Rows != ctasTable {
				t.Fatalf("storage %v, %s before Load Rows: state %v, grid %v, result table %v, summary %+v (%v)",
					storage, name, s.State, s.Grid != nil, s.ResultTable, s.Summary, s.Err)
			}
		}

		loaded := wait(t, rn.LoadCreatedRows(started))
		after := wait(t, rn.OpenJob(*run.Job))

		want := int64(fakeCTASRows)
		if storage {
			want = 10 // fakeStorage's rows
		}

		for name, s := range map[string]RunSnapshot{"loaded": loaded, "reopened after": after} {
			if s.State != RunDone || s.Grid == nil || s.ResultTable == nil || *s.ResultTable != ctasTable || CanLoadRows(s) {
				t.Fatalf("storage %v, %s: state %v, grid %v, result table %v (%v)", storage, name, s.State, s.Grid != nil, s.ResultTable, s.Err)
			}

			if rows, _, _ := s.Grid.Size(); rows != want || s.Summary == nil || s.Summary.Line != "Created table" || s.Summary.RowsNote != "" {
				t.Errorf("storage %v, %s: %d rows (want %d), summary %+v", storage, name, rows, want, s.Summary)
			}
		}

		if loaded.Job == nil || *loaded.Job != *run.Job || loaded.SQL != run.SQL || loaded.Kind != run.Kind {
			t.Errorf("storage %v: the loaded run is not a copy of the run: job %v, kind %q", storage, loaded.Job, loaded.Kind)
		}

		// Control: another Runner (another window) never asked for them.
		other, _ := newCTASRunner(t, storage)
		other.opts.Backend, other.opts.Metadata, other.opts.Jobs = be, be, be

		if s := wait(t, other.OpenJob(*run.Job)); s.Grid != nil || !CanLoadRows(s) {
			t.Errorf("storage %v: a Runner that never loaded the rows read them (grid %v)", storage, s.Grid != nil)
		}

		// The created table dropped since: Load Rows says why.
		be.dropCTAS(ctasTable)

		gone := wait(t, rn.LoadCreatedRows(started))
		if !storage && (gone.Grid != nil || gone.ResultTable != nil || gone.Summary == nil || gone.Summary.RowsNote == "") {
			t.Errorf("dropped table: grid %v, result table %v, summary %+v", gone.Grid != nil, gone.ResultTable, gone.Summary)
		}
	}
}

// CREATE TABLE IF NOT EXISTS on a table that exists did nothing: the
// summary says so and there are no rows to load (with AS SELECT or
// without).
func TestCTASSkippedHasNoRows(t *testing.T) {
	f := &FakeBackend{}

	for _, sql := range []string{
		"CREATE TABLE IF NOT EXISTS analytics.events AS SELECT 1 AS x",
		"CREATE TABLE IF NOT EXISTS analytics.events (x INT64)",
	} {
		res, err := f.Query(context.Background(), bq.QueryRequest{SQL: sql})
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}

		sum := statementSummary(res, res.JobDetails)
		if sum == nil || sum.Rows != nil || sum.Line != "Table already exists: nothing was created" {
			t.Errorf("%s: summary %+v", sql, sum)
		}
	}

	// Control: the same CTAS on a new table has rows to load.
	res, err := f.Query(context.Background(), bq.QueryRequest{SQL: "CREATE TABLE IF NOT EXISTS analytics.events_new AS SELECT 1 AS x"})
	if err != nil {
		t.Fatal(err)
	}

	if sum := statementSummary(res, res.JobDetails); sum == nil || sum.Rows == nil || sum.Line != "Created table" {
		t.Errorf("a new table: summary %+v", sum)
	}
}

// The Runner remembers at most maxRowLoads loaded jobs, forgetting the
// oldest first.
func TestRowLoadsBound(t *testing.T) {
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	job := func(i int) bq.JobRef { return bq.JobRef{Project: "p", Location: "US", JobID: "j" + strconv.Itoa(i)} }

	for i := range maxRowLoads + 1 {
		rn.noteRowLoad(job(i))
	}

	rn.noteRowLoad(job(maxRowLoads)) // again: no second entry

	if rn.rowsLoaded(job(0)) || !rn.rowsLoaded(job(1)) || !rn.rowsLoaded(job(maxRowLoads)) || len(rn.loads.order) != maxRowLoads {
		t.Errorf("after %d loads: first %v, second %v, last %v, %d kept", maxRowLoads+1,
			rn.rowsLoaded(job(0)), rn.rowsLoaded(job(1)), rn.rowsLoaded(job(maxRowLoads)), len(rn.loads.order))
	}
}
