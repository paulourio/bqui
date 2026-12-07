package app

import (
	"context"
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

// A CTAS run shows the created table's rows under its summary, over the
// Storage Read API or tabledata.list, and so does reopening its job; a
// created table that is gone leaves the summary with the reason.
func TestRunnerCTASShowsCreatedRows(t *testing.T) {
	for _, storage := range []bool{false, true} {
		rn, be := newCTASRunner(t, storage)
		be.noteCTAS(ctasTable, ctasSQL)

		run := wait(t, rn.Start(bq.QueryRequest{SQL: ctasSQL}))
		reopened := wait(t, rn.OpenJob(*run.Job))

		for name, s := range map[string]RunSnapshot{"run": run, "reopened": reopened} {
			if s.State != RunDone || s.Grid == nil || s.ResultTable == nil || *s.ResultTable != ctasTable {
				t.Fatalf("storage %v, %s: state %v, grid %v, result table %v (%v)", storage, name, s.State, s.Grid != nil, s.ResultTable, s.Err)
			}

			want := int64(fakeCTASRows)
			if storage {
				want = 10 // fakeStorage's rows
			}

			if rows, _, _ := s.Grid.Size(); rows != want || s.Summary == nil || s.Summary.Line != "Created table" || s.Summary.RowsNote != "" {
				_, lines, done := s.Grid.Size()
				t.Errorf("storage %v, %s: %d rows (want %d; lines %d complete %v total %d), summary %+v", storage, name, rows, want, lines, done, s.TotalRows, s.Summary)
			}
		}

		// Control: the created table dropped since.
		be.dropCTAS(ctasTable)

		gone := wait(t, rn.OpenJob(*run.Job))
		if !storage && (gone.Grid != nil || gone.ResultTable != nil || gone.Summary == nil || gone.Summary.RowsNote == "") {
			t.Errorf("dropped table: grid %v, result table %v, summary %+v", gone.Grid != nil, gone.ResultTable, gone.Summary)
		}
	}
}
