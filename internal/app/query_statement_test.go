package app

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// ctasBackend answers CREATE TABLE … AS SELECT the way BigQuery does:
// the created table's schema with no rows, a job whose statistics name
// the table, and (the worst case for reopening it) a destination table.
type ctasBackend struct {
	FakeBackend

	tableReads atomic.Int64
}

var ctasTable = bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "orders_2026"}

func ctasJob(ref bq.JobRef) *bigquery.Job {
	t := &bigquery.TableReference{ProjectId: ctasTable.Project, DatasetId: ctasTable.Dataset, TableId: ctasTable.Table}

	return &bigquery.Job{
		JobReference:  &bigquery.JobReference{ProjectId: ref.Project, JobId: ref.JobID, Location: ref.Location},
		Status:        &bigquery.JobStatus{State: "DONE"},
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: "CREATE TABLE …", DestinationTable: t}},
		Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
			StatementType: "CREATE_TABLE_AS_SELECT", DdlOperationPerformed: "CREATE", DdlTargetTable: t,
		}},
	}
}

func (c *ctasBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if !strings.HasPrefix(req.SQL, "CREATE TABLE") {
		return c.FakeBackend.Query(ctx, req)
	}

	ref := bq.JobRef{Project: FakeProject, JobID: "job_ctas", Location: "US"}
	dest := ctasTable

	return &bq.QueryResult{
		Job: &ref, Schema: FakeOrdersSchema(), RawRows: []byte("[]"), Destination: &dest,
		Statement: "CREATE_TABLE_AS_SELECT", JobDetails: ctasJob(ref),
	}, nil
}

func (c *ctasBackend) GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	if ref.JobID == "job_ctas" {
		return ctasJob(ref), nil
	}

	return c.FakeBackend.GetJob(ctx, ref)
}

// GetTable counts reads of the created table: reopening the CTAS job must
// not read it as the job's results.
func (c *ctasBackend) GetTable(ctx context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	if ref == ctasTable {
		c.tableReads.Add(1)
	}

	return c.FakeBackend.GetTable(ctx, ref)
}

func newCTASRunner(t *testing.T, storage bool) (*Runner, *ctasBackend) {
	t.Helper()

	be := &ctasBackend{}
	opts := RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()}

	if storage {
		opts.Storage = func(context.Context, bq.TableRef) (StorageSession, error) {
			return fakeStorage{rows: 10, perBlob: 10}, nil
		}
	}

	return NewRunner(opts), be
}

const ctasSQL = "CREATE TABLE `bqui-demo.analytics.orders_2026` AS SELECT event_id FROM `bqui-demo.analytics.events`"

// The reported bug: a CTAS showed an empty grid of the new table's columns.
func TestRunnerStatementShowsNoGrid(t *testing.T) {
	for _, storage := range []bool{false, true} {
		rn, _ := newCTASRunner(t, storage)

		s := wait(t, rn.Start(bq.QueryRequest{SQL: ctasSQL}))
		if s.State != RunDone || s.Grid != nil || s.ResultTable != nil {
			t.Fatalf("storage %v: state %v, grid %v, result table %v (%v)", storage, s.State, s.Grid != nil, s.ResultTable, s.Err)
		}

		if s.Summary == nil || s.Summary.Line != "Created table" || s.Summary.Object != ctasTable.String() {
			t.Fatalf("storage %v: summary = %+v", storage, s.Summary)
		}
	}
}

// Reopening the CTAS job (History, the past-run link, restore) shows the
// same summary and never reads the created table as its results.
func TestRunnerOpenJobStatementShowsNoGrid(t *testing.T) {
	rn, be := newCTASRunner(t, true)

	run := wait(t, rn.Start(bq.QueryRequest{SQL: ctasSQL}))
	s := wait(t, rn.OpenJob(*run.Job))

	if s.State != RunDone || s.Grid != nil || s.ResultTable != nil || be.tableReads.Load() != 0 {
		t.Fatalf("state %v, grid %v, result table %v, table reads %d (%v)",
			s.State, s.Grid != nil, s.ResultTable, be.tableReads.Load(), s.Err)
	}

	if s.Summary == nil || run.Summary == nil || !reflect.DeepEqual(*s.Summary, *run.Summary) {
		t.Fatalf("reopened summary %+v, run's %+v", s.Summary, run.Summary)
	}
}

// Controls: a SELECT and an unknown statement type with a schema keep
// their grid.
func TestRunnerSelectKeepsGrid(t *testing.T) {
	rn, _ := newCTASRunner(t, false)

	s := wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 5"}))
	if s.State != RunDone || s.Grid == nil || s.Summary != nil {
		t.Fatalf("select: state %v, grid %v, summary %+v", s.State, s.Grid != nil, s.Summary)
	}

	if rows, _, _ := s.Grid.Size(); rows != 5 {
		t.Errorf("select rows = %d", rows)
	}

	res := &bq.QueryResult{Statement: "FUTURE_KIND", Schema: FakeOrdersSchema()}
	if sum := statementSummary(res, ctasJob(bq.JobRef{JobID: "j"})); sum != nil {
		t.Errorf("unknown type: summary %+v", sum)
	}
}

// A statement without rows has nothing to export: the created table is
// not the run's result. Its summary opens in a window.
func TestRunExportSourceStatement(t *testing.T) {
	rn, _ := newCTASRunner(t, true)
	r := rn.Start(bq.QueryRequest{SQL: ctasSQL})
	wait(t, r)

	if src, _, _ := RunExportSource(r, true); src.Table != nil || src.Run != nil {
		t.Fatalf("export source = %+v", src)
	}

	// Its summary opens in a results window (user decision 2026-12-06).
	if !CanOpenResultsWindow(r.Snapshot()) {
		t.Error("a statement summary does not offer Open in New Window")
	}
}

// joblessDML answers every query as BigQuery answers a jobless INSERT:
// no job, the statement type and dmlStats only.
type joblessDML struct{ FakeBackend }

func (*joblessDML) Query(context.Context, bq.QueryRequest) (*bq.QueryResult, error) {
	return &bq.QueryResult{
		Statement: "INSERT", DMLAffected: 1, DML: &bigquery.DmlStatistics{InsertedRowCount: 1},
	}, nil
}

// A jobless DML answer shows its counts from jobs.query's dmlStats.
func TestRunnerJoblessDMLSummary(t *testing.T) {
	be := &joblessDML{}
	rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	s := wait(t, rn.Start(bq.QueryRequest{SQL: "INSERT t VALUES (1)"}))
	if s.State != RunDone || s.Grid != nil || s.Job != nil || s.Summary == nil || s.Summary.Head != "1 row inserted" {
		t.Fatalf("state %v, grid %v, job %v, summary %+v (%v)", s.State, s.Grid != nil, s.Job, s.Summary, s.Err)
	}
}
