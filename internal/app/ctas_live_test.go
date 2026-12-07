//go:build live

// Live check that a CTAS's created table is readable the way Results
// reads it: a standalone CREATE TABLE … AS SELECT into BQUI_LIVE_DATASET
// (BigQuery takes CREATE TEMP TABLE only inside a script; the table gets
// a unique name and is dropped when the test ends, also on failure), and
// a script's CTAS, whose temporary table lives in the script's anonymous
// "_script…" dataset. For each it runs the Runner as the app does (job,
// summary, then the created table's rows over the Storage Read API, and
// over tabledata.list) and logs what it read. Run with:
//
//	BQUI_LIVE_PROJECT=my-project BQUI_LIVE_DATASET=scratch \
//	  go test -tags live ./internal/app -run LiveCTASRows -v -count=1 -timeout 10m
//
// Without BQUI_LIVE_DATASET (a dataset of the project the test may write
// to) the standalone case is skipped. The statements read no stored
// table: each bills the 10 MB minimum.

package app

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"google.golang.org/api/option"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
)

const (
	liveCTASSelect = "SELECT n, n * 2 AS twice FROM UNNEST(GENERATE_ARRAY(1, 25)) AS n"
	liveCTASScript = "CREATE TEMP TABLE ctas_script AS SELECT n FROM UNNEST(GENERATE_ARRAY(1, 7)) AS n;\n" +
		"SELECT COUNT(*) AS c FROM ctas_script;\n"
)

func TestLiveCTASRows(t *testing.T) {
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

	sc, err := bqstorage.New(ctx, option.WithTokenSource(client.Tokens()))
	if err != nil {
		t.Fatal(err)
	}

	billing := func() string { return project }

	runners := map[string]*Runner{
		"storage": NewRunner(RunnerOptions{
			Backend: client, Metadata: client, Jobs: client, Storage: NewStorageOpener(sc, billing),
			Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		}),
		"tabledata.list": NewRunner(RunnerOptions{
			Backend: client, Metadata: client, Jobs: client, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		}),
	}

	dataset := os.Getenv("BQUI_LIVE_DATASET")

	for name, rn := range runners {
		// Standalone: the run and its reopened job, into a table of its
		// own, dropped at the end.
		if dataset == "" {
			t.Logf("%s: standalone CTAS skipped: set BQUI_LIVE_DATASET to a dataset of %s the test may write to", name, project)
		} else {
			table := fmt.Sprintf("`%s.%s.bqui_ctas_live_%d`", project, dataset, time.Now().UnixNano())

			t.Cleanup(func() {
				drop, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()

				if _, err := client.Query(drop, bq.QueryRequest{Project: project, SQL: "DROP TABLE IF EXISTS " + table}); err != nil {
					t.Errorf("dropping %s: %v", table, err)
				}
			})

			run := wait(t, rn.Start(bq.QueryRequest{Project: project, SQL: "CREATE TABLE " + table + " AS " + liveCTASSelect, RequireJob: true}))
			checkLiveCTAS(t, name+", standalone run", run, 25)

			if run.Job != nil {
				checkLiveCTAS(t, name+", standalone reopened", wait(t, rn.OpenJob(*run.Job)), 25)
			}
		}

		// A script's CTAS, opened as a picked statement is.
		script := wait(t, rn.Start(bq.QueryRequest{Project: project, SQL: liveCTASScript, RequireJob: true}))
		if script.Job == nil {
			t.Fatalf("%s: the script ran without a job", name)
		}

		s, err := LoadScript(ctx, client, *script.Job, true, 2)
		if err != nil || len(s.Statements) == 0 {
			t.Fatalf("%s: listing the script: %v (%d statements)", name, err, len(s.Statements))
		}

		checkLiveCTAS(t, name+", script statement 1", wait(t, rn.OpenJob(s.Statements[0].Ref)), 7)
	}
}

// checkLiveCTAS logs a CTAS run's summary and rows, and checks it read
// the created table's want rows under its summary.
func checkLiveCTAS(t *testing.T, what string, s RunSnapshot, want int64) {
	t.Helper()

	rows := int64(-1)
	if s.Grid != nil {
		rows, _, _ = s.Grid.Size()
	}

	t.Logf("%s: state %v, err %v, summary %+v, result table %v, source %q, rows %d (total %d)",
		what, s.State, s.Err, s.Summary, s.ResultTable, s.Source, rows, s.TotalRows)

	if s.Summary == nil || !ShowsCreatedRows(s.Summary.Statement) || s.Summary.RowsNote != "" {
		t.Errorf("%s: summary %+v", what, s.Summary)
	}

	if s.State != RunDone || s.TotalRows != want || s.ResultTable == nil {
		t.Errorf("%s: state %v, %d rows (want %d), result table %v", what, s.State, s.TotalRows, want, s.ResultTable)
	}
}
