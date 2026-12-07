package app

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// The loop-handled fixture replays BigQuery's child jobs for a LOOP with
// BREAK, CONTINUE, RETURN and a caught failure: ten children at their
// positions, three failures, a successful parent; each SELECT has its own
// rows, and the script answers with the last one's.
func TestFakeLoopFixture(t *testing.T) {
	f := &FakeBackend{}
	ctx := context.Background()

	res, err := f.Query(ctx, bq.QueryRequest{SQL: "-- fake-fixture: loop-handled\nLOOP\nEND LOOP;\nSELECT 1;"})
	if err != nil {
		t.Fatal(err)
	}

	if res.Statement != "SCRIPT" || res.TotalRows != 1 || res.Schema.Fields[0].Name != "done" {
		t.Errorf("answer %s, %d rows", res.Statement, res.TotalRows)
	}

	parent, _ := f.GetJob(ctx, *res.Job)
	if JobState(parent) != StatementDone || parent.Statistics.NumChildJobs != 10 {
		t.Errorf("parent %s, %d children", JobState(parent), parent.Statistics.NumChildJobs)
	}

	s, err := LoadScript(ctx, f, *res.Job, true, 10)
	if err != nil {
		t.Fatal(err)
	}

	want := []struct {
		pos   SQLPos
		state string
		err   string
	}{
		{at(6, 3), StatementDone, ""},
		{at(8, 5), StatementFailed, "boom 1"},
		{at(10, 5), StatementDone, ""},
		{at(6, 3), StatementDone, ""},
		{at(8, 5), StatementFailed, "boom 3"},
		{at(10, 5), StatementDone, ""},
		{at(6, 3), StatementDone, ""},
		{at(8, 5), StatementFailed, "boom 5"},
		{at(10, 5), StatementDone, ""},
		{at(13, 1), StatementDone, ""},
	}

	if len(s.Statements) != len(want) {
		t.Fatalf("%d statements", len(s.Statements))
	}

	for i, w := range want {
		if st := s.Statements[i]; st.Pos != w.pos || st.Leaf != w.pos || st.State != w.state || st.Error != w.err {
			t.Errorf("statement %d: %v %s %q", i+1, st.Pos, st.State, st.Error)
		}
	}

	page, err := f.ResultPage(ctx, s.Statements[3].Ref, "", 10)
	if err != nil || len(page.Rows) != 1 || page.Rows[0].F[0].V != "3" {
		t.Errorf("the second odd turn's rows: %v, %v", page, err)
	}

	if g := GroupStatements(MarkHandled(s, true)); len(g) != 4 || GroupState(MarkHandled(s, true), g[1]) != GroupHandled {
		t.Errorf("groups %+v", g)
	}

	big, err := f.Query(ctx, bq.QueryRequest{SQL: "-- fake-fixture: loop-150\nFOR r IN (SELECT 1) DO\nEND FOR;"})
	if err != nil {
		t.Fatal(err)
	}

	s, _ = LoadScript(ctx, f, *big.Job, true, 302)
	if len(s.Statements) != 302 || len(GroupStatements(s)) != 4 {
		t.Errorf("loop-150: %d statements, %d groups", len(s.Statements), len(GroupStatements(s)))
	}
}
