package app

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

func TestFakeStatements(t *testing.T) {
	analytics := func(name string) string { return FakeProject + ".analytics." + name }
	cases := []struct {
		sql             string
		typ, op, target string
		dml             string // DMLCountsText of the counts
		schema          bool
	}{
		{"CREATE TABLE `bqui-demo.analytics.t1` AS SELECT 1 AS x", "CREATE_TABLE_AS_SELECT", "CREATE", analytics("t1"), "", true},
		{"create or replace table analytics.t1 as select 1", "CREATE_TABLE_AS_SELECT", "REPLACE", analytics("t1"), "", true},
		{"CREATE TABLE IF NOT EXISTS analytics.t1 (x INT64)", "CREATE_TABLE", "SKIP", analytics("t1"), "", false},
		{"CREATE TABLE IF NOT EXISTS analytics.events (x INT64)", "CREATE_TABLE", "SKIP", analytics("events"), "", false},
		{"CREATE TEMP TABLE smoke_t AS SELECT 1 AS x", "CREATE_TABLE_AS_SELECT", "CREATE", FakeProject + "." + fakeSessionDataset + ".smoke_t", "", true},
		{"CREATE TABLE d.t (x INT64)", "CREATE_TABLE", "CREATE", FakeProject + ".d.t", "", false},
		{"CREATE OR REPLACE VIEW analytics.v1 AS SELECT 1", "CREATE_VIEW", "CREATE", analytics("v1"), "", false},
		{"CREATE SCHEMA IF NOT EXISTS scratch", "CREATE_SCHEMA", "CREATE", "", "", false},
		{"ALTER TABLE analytics.t1 SET OPTIONS (description = 'x')", "ALTER_TABLE", "", analytics("t1"), "", false},
		{"DROP TABLE analytics.t1", "DROP_TABLE", "DROP", analytics("t1"), "", false},
		{"DROP TABLE IF EXISTS analytics.t1", "DROP_TABLE", "SKIP", analytics("t1"), "", false},
		{"INSERT INTO analytics.users SELECT 1", "INSERT", "", "", "1,204 rows inserted", false},
		{"UPDATE analytics.users SET x = 1 WHERE TRUE", "UPDATE", "", "", "3 rows updated", false},
		{"DELETE FROM analytics.users WHERE TRUE", "DELETE", "", "", "2 rows deleted", false},
		{"MERGE analytics.users t USING s ON FALSE WHEN NOT MATCHED THEN INSERT ROW", "MERGE", "", "", "1,204 rows inserted · 3 updated · 0 deleted", false},
		{"TRUNCATE TABLE analytics.users", "TRUNCATE_TABLE", "", "", "1,234 rows deleted", false},
		{"CREATE OR REPLACE FUNCTION analytics.f() AS (1)", "CREATE_FUNCTION", "", "", "", false},
	}

	f := &FakeBackend{}

	for _, c := range cases {
		st, ok := f.statement(c.sql)
		if !ok {
			t.Fatalf("%s: not a statement", c.sql)
		}

		target := ""
		if st.table != nil {
			target = st.table.ProjectId + "." + st.table.DatasetId + "." + st.table.TableId
		}

		dml := ""
		if st.dml != nil {
			dml = DMLCountsText(DMLCounts(st.typ, st.dml, 0))
		}

		if st.typ != c.typ || st.op != c.op || target != c.target || dml != c.dml || st.schema != c.schema {
			t.Errorf("%s:\n got %s %s %q %q schema %v\nwant %s %s %q %q schema %v",
				c.sql, st.typ, st.op, target, dml, st.schema, c.typ, c.op, c.target, c.dml, c.schema)
		}
	}

	for _, sql := range []string{"SELECT 1", "WITH a AS (SELECT 1) SELECT * FROM a", "CALL p()", "DECLARE x INT64"} {
		if st, ok := f.statement(sql); ok {
			t.Errorf("%s: statement %+v, want a query", sql, st)
		}
	}
}

func listedTables(t *testing.T, f *FakeBackend, ds string) []string {
	t.Helper()

	list, err := f.ListTables(context.Background(), bq.DatasetRef{Project: FakeProject, Dataset: ds})
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, len(list))
	for i, e := range list {
		names[i] = e.Ref.Table
	}

	return names
}

// The fake remembers at most fakeMaxCreated tables: one more forgets the
// oldest. Control: exactly the cap keeps them all.
func TestFakeCreatedTablesBounded(t *testing.T) {
	fixed := len(listedTables(t, &FakeBackend{}, "scratch"))

	for _, n := range []int{fakeMaxCreated, fakeMaxCreated + 1} {
		f := &FakeBackend{}
		for i := range n {
			f.statement(fmt.Sprintf("CREATE TABLE scratch.t%03d AS SELECT 1", i))
		}

		names := listedTables(t, f, "scratch")
		if len(names) != fixed+fakeMaxCreated {
			t.Fatalf("%d creates: %d tables listed, want %d", n, len(names), fixed+fakeMaxCreated)
		}

		first := slices.Contains(names, "t000")
		if first != (n == fakeMaxCreated) || !slices.Contains(names, fmt.Sprintf("t%03d", n-1)) {
			t.Errorf("%d creates: t000 listed %v, newest listed %v", n, first, slices.Contains(names, fmt.Sprintf("t%03d", n-1)))
		}
	}
}

func TestFakeDropForgetsTable(t *testing.T) {
	f := &FakeBackend{}
	f.statement("CREATE TABLE analytics.orders_2026 AS SELECT 1")

	if !slices.Contains(listedTables(t, f, "analytics"), "orders_2026") {
		t.Fatal("created table not listed")
	}

	f.statement("DROP TABLE analytics.orders_2026")

	if slices.Contains(listedTables(t, f, "analytics"), "orders_2026") {
		t.Fatal("dropped table still listed")
	}

	if st, _ := f.statement("CREATE TEMP TABLE tmp AS SELECT 1"); st.op != "CREATE" || len(f.created) != 0 {
		t.Errorf("temporary table: op %s, remembered %v", st.op, f.created)
	}
}

// End to end over the fake: statements show summaries (also when
// reopened), a CTAS with its created table's rows under it once Load
// Rows asked for them, queries keep their grid.
func TestRunnerFakeStatements(t *testing.T) {
	be := &FakeBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	started := rn.Start(bq.QueryRequest{SQL: "CREATE OR REPLACE TABLE `bqui-demo.analytics.orders_2026` AS SELECT 1 AS x"})
	ctas := wait(t, started)
	want := &StatementSummary{
		Statement: "CREATE_TABLE_AS_SELECT", Head: "CREATE TABLE", Line: "Created table", Object: "bqui-demo.analytics.orders_2026",
		Target: &StatementTarget{
			Info:    ObjectInfo{Kind: KindTable, Project: FakeProject, Dataset: "analytics", Name: "orders_2026", TableType: "TABLE"},
			Preview: true, Reveal: true,
		},
		Rows: &bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "orders_2026"},
	}

	if ctas.State != RunDone || ctas.Grid != nil || !reflect.DeepEqual(ctas.Summary, want) {
		t.Fatalf("CTAS: state %v, grid %v, summary %+v (%v)", ctas.State, ctas.Grid != nil, ctas.Summary, ctas.Err)
	}

	if s := wait(t, rn.LoadCreatedRows(started)); s.Grid == nil || !reflect.DeepEqual(s.Summary, want) {
		t.Fatalf("CTAS after Load Rows: grid %v, summary %+v (%v)", s.Grid != nil, s.Summary, s.Err)
	}

	if s := wait(t, rn.OpenJob(*ctas.Job)); s.Grid == nil || !reflect.DeepEqual(s.Summary, want) {
		t.Fatalf("reopened CTAS: grid %v, summary %+v (%v)", s.Grid != nil, s.Summary, s.Err)
	}

	plain := wait(t, rn.Start(bq.QueryRequest{SQL: "CREATE TABLE `bqui-demo.analytics.plain_2026` (x INT64)"}))
	if plain.Summary == nil || plain.Grid != nil || plain.ResultTable != nil {
		t.Fatalf("CREATE TABLE: summary %+v, grid %v, result table %v", plain.Summary, plain.Grid != nil, plain.ResultTable)
	}

	merge := wait(t, rn.Start(bq.QueryRequest{SQL: "MERGE analytics.users t USING s ON FALSE WHEN NOT MATCHED THEN INSERT ROW"}))
	if merge.Summary == nil || merge.Summary.Head != "1,204 rows inserted · 3 updated · 0 deleted" || merge.Grid != nil {
		t.Fatalf("MERGE: summary %+v, grid %v", merge.Summary, merge.Grid != nil)
	}

	for sql, rows := range map[string]int64{
		"SELECT * FROM `bqui-demo.analytics.events` LIMIT 5":                                5,
		"SELECT * FROM `bqui-demo.analytics.events` LIMIT 3 -- fake-statement: FUTURE_KIND": 3,
	} {
		s := wait(t, rn.Start(bq.QueryRequest{SQL: sql}))
		if s.Summary != nil || s.Grid == nil {
			t.Fatalf("%s: summary %+v, grid %v", sql, s.Summary, s.Grid != nil)
		}

		if n, _, _ := s.Grid.Size(); n != rows {
			t.Errorf("%s: %d rows", sql, n)
		}
	}
}
