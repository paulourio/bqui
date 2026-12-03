//go:build live

// Live check of FindTempTable against BigQuery: a script that creates temp
// tables (two whose names differ only in case, one in a FOR loop, one later
// dropped, one inside IF) and ends with a SELECT, then the lookup of each
// Temp Tables row and the rows of the tables it finds. Run with:
//
//	BQUI_LIVE_PROJECT=my-project go test -tags live ./internal/app \
//	  -run LiveTempTables -v -count=1 -timeout 10m
//
// The script reads no stored table: each of its dozen statements bills
// the 10 MB minimum. The test logs every child job's fields the lookup
// reads, so a mismatch shows what BigQuery sent.

package app

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/temptables"
)

const liveTempScript = `CREATE TEMP TABLE Stage AS SELECT 1 AS x;
CREATE TEMP TABLE stage AS SELECT 5 AS x;
FOR r IN (SELECT n FROM UNNEST([1, 2, 3]) AS n) DO
  CREATE OR REPLACE TEMP TABLE looped AS SELECT r.n AS n;
END FOR;
CREATE TEMP TABLE gone AS SELECT 2 AS y;
DROP TABLE gone;
IF (SELECT COUNT(*) FROM Stage) > 0 THEN
  CREATE TEMP TABLE nested (k INT64);
END IF;
SELECT x + 40 AS answer FROM Stage;
`

func TestLiveTempTables(t *testing.T) {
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

	creates, err := temptables.Find(liveTempScript)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, c := range creates {
		names = append(names, c.Name)
	}

	if got := strings.Join(names, ","); got != "Stage,stage,looped,gone,nested" {
		t.Errorf("parsed temp tables %q", got)
	}

	res, err := client.Query(ctx, bq.QueryRequest{SQL: liveTempScript, RequireJob: true})
	if err != nil {
		t.Fatal(err)
	}

	if res.Job == nil {
		t.Fatal("the script ran without a job")
	}

	run := *res.Job
	t.Logf("run %s.%s (%s), statement %s, destination %v", run.Project, run.JobID, run.Location, res.Statement, res.Destination)

	logChildJobs(ctx, t, client, run)

	for _, tc := range []struct {
		name string
		rows string // a value the table's rows hold; "" for a failed lookup
		err  error
	}{
		{name: "Stage", rows: `"1"`},
		{name: "stage", rows: `"5"`}, // names are case-sensitive
		{name: "STAGE", err: ErrTempNotCreated},
		{name: "looped", rows: `"3"`}, // the last iteration's table
		{name: "nested"},
		{name: "gone", err: ErrTempDropped},
		{name: "never", err: ErrTempNotCreated},
		{name: "", rows: `"41"`}, // the result
	} {
		ref, err := FindTempTable(ctx, client, run, tc.name)
		if !errors.Is(err, tc.err) {
			t.Errorf("%q: error %v, want %v", tc.name, err, tc.err)

			continue
		}

		if err != nil {
			t.Logf("%q: %s", tc.name, TempLookupMessage(tc.name, err))

			continue
		}

		page, err := client.ListRowsRaw(ctx, ref, "", 10)
		if err != nil {
			t.Errorf("%q → %s.%s.%s: rows: %v", tc.name, ref.Project, ref.Dataset, ref.Table, err)

			continue
		}

		t.Logf("%q → %s.%s.%s: %d rows %s", tc.name, ref.Project, ref.Dataset, ref.Table, page.TotalRows, page.Rows)

		if tc.rows != "" && !strings.Contains(string(page.Rows), tc.rows) {
			t.Errorf("%q: rows %s lack %s", tc.name, page.Rows, tc.rows)
		}
	}
}

// logChildJobs logs, newest first, the fields of run's child jobs that
// FindTempTable reads.
func logChildJobs(ctx context.Context, t *testing.T, client *bq.Client, run bq.JobRef) {
	t.Helper()

	page, err := client.ListJobs(ctx, bq.JobFilter{Project: run.Project, ParentJobID: run.JobID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range page.Jobs {
		var b strings.Builder

		b.WriteString(c.JobReference.JobId)

		if st := c.Statistics; st != nil {
			if s := st.ScriptStatistics; s != nil {
				b.WriteString(" eval=" + s.EvaluationKind)

				if len(s.StackFrames) > 0 && s.StackFrames[0] != nil {
					b.WriteString(" text=" + strings.Join(strings.Fields(s.StackFrames[0].Text), " "))
				}
			}

			if q := st.Query; q != nil {
				b.WriteString(" type=" + q.StatementType + " ddl=" + q.DdlOperationPerformed)

				if d := q.DdlTargetTable; d != nil {
					b.WriteString(" ddlTarget=" + d.DatasetId + "." + d.TableId)
				}
			}
		}

		if d := destination(c.Configuration); d != nil {
			b.WriteString(" dest=" + d.Dataset + "." + d.Table)
		}

		if c.ErrorResult != nil {
			b.WriteString(" error=" + c.ErrorResult.Message)
		}

		t.Log(b.String())
	}
}
