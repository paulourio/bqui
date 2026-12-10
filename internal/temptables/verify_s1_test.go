package temptables_test

import (
	"testing"

	"github.com/paulourio/bqui/internal/temptables"
)

func TestBug_S1_10b_PipeCreateTempAndSessionCreateMissed(t *testing.T) {
	sql := "FROM src |> CREATE TEMP TABLE tmp_pipe;\nCREATE TABLE _SESSION.tmp_sess AS SELECT 1;"
	got, err := temptables.Find(sql)
	if err != nil {
		t.Fatalf("Find unexpected err: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("temptables.Find(%q) = %+v, want 2 temp tables (tmp_pipe and tmp_sess)", sql, got)
	}

	if name, ok := temptables.Target("FROM src |> CREATE TEMP TABLE tmp_pipe"); !ok || name != "tmp_pipe" {
		t.Errorf("temptables.Target(pipe CREATE TEMP TABLE) = (%q, %v), want (\"tmp_pipe\", true)", name, ok)
	}

	if name, ok := temptables.Target("CREATE TABLE _SESSION.tmp_sess AS SELECT 1"); !ok || name != "tmp_sess" {
		t.Fatalf("temptables.Target(CREATE TABLE _SESSION.tmp_sess) = (%q, %v), want (\"tmp_sess\", true)", name, ok)
	}
}
