package app

import (
	"context"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// Statements EXECUTE IMMEDIATE runs share their leaf frame ("Dynamic SQL"
// at 1:1): the whole stack keys them, so the two EXECUTE IMMEDIATE
// statements on lines 2 and 3 stay apart and the one a loop runs twice
// at 6:3 groups. They take their EXECUTE IMMEDIATE's position and their
// dynamic SQL's text, and refuse sort edits.
func TestDynamicSQLGroups(t *testing.T) {
	f := &FakeBackend{}
	ctx := context.Background()

	res, err := f.Query(ctx, bq.QueryRequest{SQL: "-- fake-fixture: dynamic-sql\nSELECT 1;"})
	if err != nil {
		t.Fatal(err)
	}

	s, err := LoadScript(ctx, f, *res.Job, true, 4)
	if err != nil || len(s.Statements) != 4 {
		t.Fatalf("%d statements (%v)", len(s.Statements), err)
	}

	var runs [][]int
	for _, g := range GroupStatements(s) {
		runs = append(runs, g.Runs)
	}

	if !slices.EqualFunc(runs, [][]int{{0}, {1}, {2, 3}}, slices.Equal) {
		t.Errorf("groups %v, want [0] [1] [2 3]", runs)
	}

	if st := s.Statements[1]; st.Pos != (SQLPos{3, 1}) || st.Text != "SELECT 2 AS b" || st.Procedure != DynamicSQLProcedure {
		t.Errorf("statement 2 at %v, text %q, procedure %q", st.Pos, st.Text, st.Procedure)
	}

	if got := StatementEditRefusal(s, 0); got != ReasonStatementDynamic {
		t.Errorf("sort edit of dynamic SQL: %q", got)
	}

	// Control: the leaf alone (the old key) would put all four together.
	leaf := map[StatementKey]int{}
	for _, st := range s.Statements {
		leaf[StatementKey{Stack: frameKey(st.Procedure, st.Leaf)}]++
	}

	if len(leaf) != 1 {
		t.Errorf("leaf keys %v: the fixture no longer shares the leaf", leaf)
	}
}

// A procedure's statement called from two CALLs makes two groups: its
// frames differ in the CALL's.
func TestProcedureCalledTwiceGroups(t *testing.T) {
	st := func(stack string) Statement {
		return Statement{Stack: stack, Procedure: "p.d.proc", Leaf: SQLPos{3, 3}}
	}

	s := Script{Statements: []Statement{
		st("p.d.proc@3:3|@5:1"), st("p.d.proc@3:3|@9:1"), st("p.d.proc@3:3|@5:1"),
	}}

	g := GroupStatements(s)
	if len(g) != 2 || !slices.Equal(g[0].Runs, []int{0, 2}) || !slices.Equal(g[1].Runs, []int{1}) {
		t.Errorf("groups %+v", g)
	}
}
