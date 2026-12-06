//go:build live

// Live check of LoadScript against BigQuery: a script with a temp table,
// an IF whose condition runs as an expression child job and a final
// query. It logs what jobs.list sends for each child (stack frames,
// whether a query plan is listed), so the statement listing's reading of
// them can be checked against BigQuery. Run with:
//
//	BQUI_LIVE_PROJECT=my-project go test -tags live ./internal/app \
//	  -run LiveScript -v -count=1 -timeout 10m
//
// The script reads no stored table: each of its statements bills the
// 10 MB minimum.

package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

const liveScript = `CREATE TEMP TABLE t AS
SELECT n FROM UNNEST([1, 2, 3]) AS n;
IF (SELECT COUNT(*) FROM t) > 0 THEN
  SELECT 'some' AS answer;
END IF;
SELECT SUM(n) AS total
FROM t;
`

func TestLiveScript(t *testing.T) {
	project := os.Getenv("BQUI_LIVE_PROJECT")
	if project == "" {
		t.Skip("BQUI_LIVE_PROJECT not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	client, err := bq.New(ctx, bq.Options{Project: project})
	if err != nil {
		t.Fatal(err)
	}

	res, err := client.Query(ctx, bq.QueryRequest{SQL: liveScript, RequireJob: true})
	if err != nil {
		t.Fatal(err)
	}

	if res.Job == nil {
		t.Fatal("the script ran without a job")
	}

	parent, err := client.GetJob(ctx, *res.Job)
	if err != nil {
		t.Fatal(err)
	}

	if !IsScriptJob(parent) {
		t.Fatalf("parent is not a script: %+v", parent.Statistics)
	}

	t.Logf("parent %s: statement %s, numChildJobs %d, plan stages %d", res.Job.JobID,
		parent.Statistics.Query.StatementType, parent.Statistics.NumChildJobs, len(parent.Statistics.Query.QueryPlan))

	s, err := LoadScript(ctx, client, *res.Job, true, parent.Statistics.NumChildJobs)
	if err != nil {
		t.Fatal(err)
	}

	if int64(len(s.Statements)) != parent.Statistics.NumChildJobs || s.Cut {
		t.Errorf("listed %d statements (cut %v), numChildJobs %d", len(s.Statements), s.Cut, parent.Statistics.NumChildJobs)
	}

	expressions := 0

	for i, st := range s.Statements {
		t.Logf("%d: %s %s kind %s expression %v pos %v end %v procedure %q listed stages %+v text %q",
			st.Number, st.Ref.JobID, st.State, st.Kind, st.Expression, st.Pos, st.End, st.Procedure, st.Stages, st.FirstLine(80))

		if st.Expression {
			expressions++
		}

		if i > 0 && st.Pos.Line < s.Statements[i-1].Pos.Line {
			t.Errorf("statement %d starts at line %d, before statement %d (line %d)", st.Number, st.Pos.Line, i, s.Statements[i-1].Pos.Line)
		}

		j, err := client.GetJob(ctx, st.Ref)
		if err != nil {
			t.Errorf("jobs.get %s: %v", st.Ref.JobID, err)

			continue
		}

		t.Logf("   jobs.get stages %+v (listed known: %v)", StagesOf(j), st.Stages.Known)
	}

	if expressions != 1 {
		t.Errorf("%d expression child jobs, want the IF condition's", expressions)
	}

	if s.Statements[0].Pos != (SQLPos{1, 1}) {
		t.Errorf("first statement at %v, want 1:1", s.Statements[0].Pos)
	}

	if i := s.ResultStatement(); i != len(s.Statements)-1 {
		t.Errorf("result statement %d of %d", i, len(s.Statements))
	}
}
