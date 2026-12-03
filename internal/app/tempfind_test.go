package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// childJobs is a JobsBackend holding one parent job and its children,
// newest first, paged like jobs.list.
type childJobs struct {
	parent   *bigquery.Job
	children []*bigquery.JobListJobs
	listed   int // child jobs returned so far
}

func (c *childJobs) GetJob(context.Context, bq.JobRef) (*bigquery.Job, error) { return c.parent, nil }

func (c *childJobs) CancelJob(context.Context, bq.JobRef) error { return nil }

func (c *childJobs) ListJobs(_ context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	if f.ParentJobID != "parent" {
		return nil, fmt.Errorf("parent %q", f.ParentJobID)
	}

	start, _ := strconv.Atoi(f.PageToken)
	end := min(start+f.Limit, len(c.children))
	page := &bq.JobPage{Jobs: c.children[start:end]}
	c.listed += end - start

	if end < len(c.children) {
		page.NextPageToken = strconv.Itoa(end)
	}

	return page, nil
}

func scriptParent() *bigquery.Job {
	return &bigquery.Job{Statistics: &bigquery.JobStatistics{
		NumChildJobs: 1, Query: &bigquery.JobStatistics2{StatementType: "SCRIPT"},
	}}
}

// ddlChild is a child job that ran sql, a DDL statement on the script's
// temp table id.
func ddlChild(sql, typ, op, id string) *bigquery.JobListJobs {
	return ddlChildIn("_script1", sql, typ, op, id)
}

// ddlChildIn is a child job that ran sql, a DDL statement on table id of
// dataset ds.
func ddlChildIn(ds, sql, typ, op, id string) *bigquery.JobListJobs {
	return &bigquery.JobListJobs{
		Statistics: &bigquery.JobStatistics{
			ScriptStatistics: &bigquery.ScriptStatistics{
				EvaluationKind: "STATEMENT", StackFrames: []*bigquery.ScriptStackFrame{{Text: sql}},
			},
			Query: &bigquery.JobStatistics2{
				StatementType: typ, DdlOperationPerformed: op,
				DdlTargetTable: &bigquery.TableReference{ProjectId: "p", DatasetId: ds, TableId: id},
			},
		},
	}
}

// textOnly drops c's DDL target, leaving its statement text and
// destination table to name it.
func textOnly(c *bigquery.JobListJobs) *bigquery.JobListJobs {
	t := c.Statistics.Query.DdlTargetTable
	c.Statistics.Query.DdlTargetTable = nil
	c.Configuration = &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{DestinationTable: t}}

	return c
}

func selectChild(kind, table string) *bigquery.JobListJobs {
	return &bigquery.JobListJobs{
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
			DestinationTable: &bigquery.TableReference{ProjectId: "p", DatasetId: "_script1", TableId: table},
		}},
		Statistics: &bigquery.JobStatistics{
			ScriptStatistics: &bigquery.ScriptStatistics{EvaluationKind: kind},
			Query:            &bigquery.JobStatistics2{StatementType: "SELECT"},
		},
	}
}

var runRef = bq.JobRef{Project: "p", JobID: "parent"}

func TestFindTempTableScript(t *testing.T) {
	failed := ddlChild("CREATE OR REPLACE TEMP TABLE loop AS SELECT 9 x", "CREATE_TABLE_AS_SELECT", "REPLACE", "loop")
	failed.ErrorResult = &bigquery.ErrorProto{Message: "boom"}

	be := &childJobs{parent: scriptParent(), children: []*bigquery.JobListJobs{
		selectChild("EXPRESSION", "anon_condition"), // an IF condition: skipped
		failed,
		// A permanent table with a temp table's name is not it.
		ddlChildIn("d", "CREATE OR REPLACE TABLE d.loop AS SELECT x FROM loop", "CREATE_TABLE_AS_SELECT", "REPLACE", "loop"),
		textOnly(ddlChildIn("d", "DROP TABLE d.once", "DROP_TABLE", "DROP", "once")),
		selectChild("STATEMENT", "anon_last"),
		ddlChild("DROP TABLE gone", "DROP_TABLE", "DROP", "gone"),
		// The newest iteration of a loop wins.
		ddlChild("CREATE OR REPLACE TEMP TABLE loop AS SELECT 3 x", "CREATE_TABLE_AS_SELECT", "REPLACE", "loop"),
		ddlChildIn("_script0", "CREATE OR REPLACE TEMP TABLE loop AS SELECT 2 x", "CREATE_TABLE_AS_SELECT", "REPLACE", "loop"),
		ddlChild("CREATE TEMP TABLE IF NOT EXISTS once (x INT64)", "CREATE_TABLE", "SKIP", "once"),
		// Without a DDL target, the statement text names the table.
		textOnly(ddlChild("CREATE TEMP TABLE `Once` (x INT64)", "CREATE_TABLE", "CREATE", "Once")),
		ddlChild("CREATE TEMP TABLE once (x INT64)", "CREATE_TABLE", "CREATE", "once"),
		ddlChild("CREATE TEMP TABLE gone AS SELECT 1 x", "CREATE_TABLE_AS_SELECT", "CREATE", "gone"),
		selectChild("STATEMENT", "anon_first"),
	}}

	cases := []struct {
		name  string
		table string
		err   error
	}{
		{"", "anon_last", nil},
		{"loop", "loop", nil},
		{"LOOP", "", ErrTempNotCreated}, // names are case-sensitive
		{"Once", "Once", nil},
		{"once", "once", nil},
		{"gone", "", ErrTempDropped},
		{"missing", "", ErrTempNotCreated},
	}

	for _, tc := range cases {
		got, err := FindTempTable(context.Background(), be, runRef, tc.name)
		if !errors.Is(err, tc.err) || err == nil && got != (bq.TableRef{Project: "p", Dataset: "_script1", Table: tc.table}) {
			t.Errorf("%q: %v, %v; want %s, %v", tc.name, got, err, tc.table, tc.err)
		}
	}
}

func TestFindTempTableSingleStatement(t *testing.T) {
	parent := &bigquery.Job{
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
			DestinationTable: &bigquery.TableReference{ProjectId: "p", DatasetId: "_anon", TableId: "anon1"},
		}},
		Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{StatementType: "SELECT"}},
	}
	be := &childJobs{parent: parent}

	if got, err := FindTempTable(context.Background(), be, runRef, ""); err != nil || got.Table != "anon1" {
		t.Errorf("result = %v, %v", got, err)
	}

	if _, err := FindTempTable(context.Background(), be, runRef, "t"); !errors.Is(err, ErrTempNotCreated) {
		t.Errorf("temp of a single statement: %v", err)
	}

	parent.Configuration.Query.DestinationTable = nil
	if _, err := FindTempTable(context.Background(), be, runRef, ""); !errors.Is(err, ErrTempNoResult) {
		t.Errorf("no destination: %v", err)
	}

	if be.listed != 0 {
		t.Errorf("listed %d child jobs of a single statement", be.listed)
	}
}

// The lookup reads at most MaxTempChildJobs child jobs: a match at the
// last one read is found, one past it is not.
func TestFindTempTableCap(t *testing.T) {
	for _, tc := range []struct {
		at  int
		err error
	}{{MaxTempChildJobs - 1, nil}, {MaxTempChildJobs, ErrTempCap}} {
		be := &childJobs{parent: scriptParent()}
		for i := range MaxTempChildJobs + 50 {
			name := "other"
			if i == tc.at {
				name = "target"
			}

			be.children = append(be.children, ddlChild("CREATE TEMP TABLE "+name+" AS SELECT 1 x", "CREATE_TABLE_AS_SELECT", "CREATE", name))
		}

		_, err := FindTempTable(context.Background(), be, runRef, "target")
		if !errors.Is(err, tc.err) {
			t.Errorf("match at %d: %v, want %v", tc.at, err, tc.err)
		}

		if be.listed > MaxTempChildJobs {
			t.Errorf("match at %d: listed %d child jobs", tc.at, be.listed)
		}
	}
}

func TestTempRunJob(t *testing.T) {
	if _, err := TempRunJob(nil); !errors.Is(err, ErrTempNoRun) {
		t.Errorf("no runs: %v", err)
	}

	runs := []store.Run{
		{JobID: "resort", Project: "p", SQL: resortPrefix + "p.job_1 by x ASC\nSELECT 1"},
		{JobID: "job_1", Project: "p", Location: "EU"},
	}

	if got, err := TempRunJob(runs); err != nil || got != (bq.JobRef{Project: "p", JobID: "job_1", Location: "EU"}) {
		t.Errorf("latest = %v, %v", got, err)
	}
}

func TestTempLookupMessage(t *testing.T) {
	cases := map[string]string{
		TempLookupMessage("Orders", ErrTempNotCreated): "Orders was not created in the last run",
		TempLookupMessage("", ErrTempNoRun):            "Run the query first: the result is read from the last run",
		TempLookupMessage("t", ErrTempCap):             "t is not among the newest 1000 child jobs of the last run",
		TempLookupMessage("", ErrTempCap):              "Could not find the result in the last run: not found in the child jobs read",
	}

	for got, want := range cases {
		if got != want {
			t.Errorf("message %q, want %q", got, want)
		}
	}
}

// End to end on the fake backend: a script's child jobs name its temp
// tables and its result.
func TestFindTempTableFake(t *testing.T) {
	f := &FakeBackend{}

	sql := strings.Join([]string{
		"CREATE TEMP TABLE stage AS SELECT 1 x;",
		"CREATE OR REPLACE TEMP TABLE stage AS SELECT 2 x;",
		"CREATE TEMP TABLE dropped AS SELECT 1 x;",
		"DROP TABLE dropped;",
		"SELECT x FROM stage",
	}, "\n")

	res, qerr := f.Query(context.Background(), bq.QueryRequest{SQL: sql})
	if qerr != nil {
		t.Fatal(qerr)
	}

	ds := "_script" + res.Job.JobID

	if got, err := FindTempTable(context.Background(), f, *res.Job, "stage"); err != nil || got != (bq.TableRef{Project: FakeProject, Dataset: ds, Table: "stage"}) {
		t.Errorf("stage = %v, %v", got, err)
	}

	if got, err := FindTempTable(context.Background(), f, *res.Job, ""); err != nil || got.Table != "anon4" {
		t.Errorf("result = %v, %v", got, err)
	}

	if _, err := FindTempTable(context.Background(), f, *res.Job, "dropped"); !errors.Is(err, ErrTempDropped) {
		t.Errorf("dropped: %v", err)
	}

	// Child jobs stay out of the job history.
	page, err := f.ListJobs(context.Background(), bq.JobFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}

	for _, j := range page.Jobs {
		if strings.HasPrefix(j.JobReference.JobId, "script_job_") {
			t.Fatalf("history lists child job %s", j.JobReference.JobId)
		}
	}
}
