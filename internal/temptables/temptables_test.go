package temptables

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/sqlast"
)

func names(cs []Create) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}

	return out
}

func TestFind(t *testing.T) {
	cases := []struct {
		name, sql string
		want      []string
	}{
		{"plain", "CREATE TEMP TABLE a AS SELECT 1 x", []string{"a"}},
		{"pipe session", "FROM src |> CREATE TABLE _SESSION.tmp_pipe_sess", []string{"tmp_pipe_sess"}},
		{"temporary or replace", "CREATE OR REPLACE TEMPORARY TABLE b (x INT64)", []string{"b"}},
		{"quoted", "CREATE TEMP TABLE `my-tbl` AS SELECT 1 x", []string{"my-tbl"}},
		{"not temp", "CREATE TABLE d.t AS SELECT 1 x", nil},
		{"query", "SELECT 1 FROM t", nil},
		{
			"for loop",
			"FOR r IN (SELECT 1 n) DO\n  CREATE OR REPLACE TEMP TABLE looped AS SELECT r.n;\nEND FOR",
			[]string{"looped"},
		},
		{
			"if elseif else",
			"IF TRUE THEN CREATE TEMP TABLE i1 AS SELECT 1 x; ELSEIF FALSE THEN CREATE TEMP TABLE i2 AS SELECT 2 x; ELSE CREATE TEMP TABLE i3 AS SELECT 3 x; END IF",
			[]string{"i1", "i2", "i3"},
		},
		{
			"block and handler",
			"BEGIN CREATE TEMP TABLE b1 AS SELECT 1 x; EXCEPTION WHEN ERROR THEN CREATE TEMP TABLE b2 AS SELECT 2 x; END",
			[]string{"b1", "b2"},
		},
		{
			"loop while repeat",
			"LOOP CREATE TEMP TABLE l1 AS SELECT 1 x; LEAVE; END LOOP;\n" +
				"WHILE FALSE DO CREATE TEMP TABLE w1 AS SELECT 1 x; END WHILE;\n" +
				"REPEAT CREATE TEMP TABLE r1 AS SELECT 1 x; UNTIL TRUE END REPEAT",
			[]string{"l1", "w1", "r1"},
		},
		{
			"case statement",
			"CASE WHEN TRUE THEN CREATE TEMP TABLE c1 AS SELECT 1 x; ELSE CREATE TEMP TABLE c2 AS SELECT 2 x; END CASE",
			[]string{"c1", "c2"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Find(tc.sql)
			if err != nil {
				t.Fatalf("Find: %v", err)
			}

			if !slices.Equal(names(got), tc.want) {
				t.Errorf("names = %q, want %q", names(got), tc.want)
			}
		})
	}
}

func TestFindOffsets(t *testing.T) {
	sql := "FOR r IN (SELECT 1 n) DO\n  CREATE TEMP TABLE looped AS SELECT r.n;\nEND FOR"

	got, err := Find(sql)
	if err != nil || len(got) != 1 {
		t.Fatalf("Find = %v, %v", got, err)
	}

	if want := strings.Index(sql, "CREATE"); got[0].Offset != want {
		t.Errorf("offset = %d, want %d", got[0].Offset, want)
	}
}

func TestFindErrors(t *testing.T) {
	if _, err := Find("CREATE TEMP TABLE AS SELECT"); !errors.Is(err, sqlast.ErrScriptParse) {
		t.Errorf("syntax error: err = %v", err)
	}

	// Control just under the bound parses; one byte over is refused.
	pad := func(n int) string { return "SELECT 1" + strings.Repeat(" ", n-len("SELECT 1")) }
	if _, err := Find(pad(sqlast.MaxSQLBytes)); err != nil {
		t.Errorf("at the bound: %v", err)
	}

	if _, err := Find(pad(sqlast.MaxSQLBytes + 1)); !errors.Is(err, sqlast.ErrScriptTooLarge) {
		t.Errorf("over the bound: err = %v", err)
	}
}

func TestTarget(t *testing.T) {
	cases := []struct {
		sql  string
		want string
		ok   bool
	}{
		{"CREATE TEMP TABLE a AS SELECT 1 x", "a", true},
		{"CREATE TEMP TABLE Stage (x INT64)", "Stage", true},
		{"CREATE TEMP TABLE _SESSION.s AS SELECT 1 x", "s", true},
		{"FROM src |> CREATE TABLE _SESSION.tmp_pipe_sess", "tmp_pipe_sess", true},
		{"DROP TABLE a", "a", true},
		{"DROP TABLE IF EXISTS `my-tbl`", "my-tbl", true},
		{"DROP TABLE _session.s", "s", true},
		// Permanent tables, even with a temp table's name.
		{"CREATE OR REPLACE TABLE p.d.t AS SELECT 1 x", "", false},
		{"CREATE TABLE t AS SELECT 1 x", "", false},
		{"DROP TABLE d.t", "", false},
		{"DROP TABLE p.d.t", "", false},
		{"DROP VIEW v", "", false},
		{"SELECT 1", "", false},
		{"INSERT INTO a VALUES (1)", "", false},
		{"not sql", "", false},
	}

	for _, tc := range cases {
		if got, ok := Target(tc.sql); got != tc.want || ok != tc.ok {
			t.Errorf("Target(%q) = %q, %v; want %q, %v", tc.sql, got, ok, tc.want, tc.ok)
		}
	}
}

// TestPipeCreateTempAndSessionTable: |> CREATE TEMP TABLE and CREATE TABLE _SESSION.x are temp
// tables for Find and Target.
func TestPipeCreateTempAndSessionTable(t *testing.T) {
	sql := "FROM src |> CREATE TEMP TABLE tmp_pipe;\nCREATE TABLE _SESSION.tmp_sess AS SELECT 1;"
	got, err := Find(sql)
	if err != nil {
		t.Fatalf("Find unexpected err: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("Find(%q) = %+v, want 2 temp tables (tmp_pipe and tmp_sess)", sql, got)
	}

	if name, ok := Target("FROM src |> CREATE TEMP TABLE tmp_pipe"); !ok || name != "tmp_pipe" {
		t.Errorf("Target(pipe CREATE TEMP TABLE) = (%q, %v), want (\"tmp_pipe\", true)", name, ok)
	}

	if name, ok := Target("CREATE TABLE _SESSION.tmp_sess AS SELECT 1"); !ok || name != "tmp_sess" {
		t.Fatalf("Target(CREATE TABLE _SESSION.tmp_sess) = (%q, %v), want (\"tmp_sess\", true)", name, ok)
	}
}
