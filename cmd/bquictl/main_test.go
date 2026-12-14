package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func testBQClient(t *testing.T, h http.HandlerFunc) *bq.Client {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	c, err := bq.New(context.Background(), bq.Options{
		Project:       "proj",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/bigquery/v2/"),
			option.WithHTTPClient(srv.Client()),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func TestRunVersionAndUnknownCommands(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run(context.Background(), []string{"-version"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "bquictl ") {
		t.Fatalf("-version: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()

	if code := run(context.Background(), nil, &out, &errBuf); code != 2 {
		t.Fatalf("no args: code=%d, want 2", code)
	}

	out.Reset()
	errBuf.Reset()

	if code := run(context.Background(), []string{"nope"}, &out, &errBuf); code != 2 || !strings.Contains(errBuf.String(), "unknown command") {
		t.Fatalf("unknown cmd: code=%d err=%q", code, errBuf.String())
	}
}

func TestRunLsArgValidationAndOutput(t *testing.T) {
	c := testBQClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2")

		switch path {
		case "/projects/proj/datasets":
			_ = json.NewEncoder(w).Encode(bigquery.DatasetList{
				Datasets: []*bigquery.DatasetListDatasets{{
					DatasetReference: &bigquery.DatasetReference{ProjectId: "proj", DatasetId: "ds1"},
					Location:         "US",
				}},
			})
		case "/projects/proj/datasets/ds1/tables":
			_ = json.NewEncoder(w).Encode(bigquery.TableList{
				Tables: []*bigquery.TableListTables{{
					TableReference: &bigquery.TableReference{ProjectId: "proj", DatasetId: "ds1", TableId: "t1"},
					Type:           "TABLE",
				}},
			})
		default:
			http.NotFound(w, r)
		}
	})

	var out, errBuf bytes.Buffer
	g := &globals{stdout: &out, stderr: &errBuf}

	// Extra positional args must be rejected.
	if err := runLs(context.Background(), g, c, []string{"proj", "extra"}); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("runLs extra arg: err=%v, want usage error", err)
	}

	// 0 args lists default project's datasets.
	if err := runLs(context.Background(), g, c, nil); err != nil || !strings.Contains(out.String(), "ds1") {
		t.Fatalf("runLs default: err=%v out=%q", err, out.String())
	}

	// 1 arg project.dataset lists tables.
	out.Reset()

	if err := runLs(context.Background(), g, c, []string{"proj.ds1"}); err != nil || !strings.Contains(out.String(), "t1") {
		t.Fatalf("runLs tables: err=%v out=%q", err, out.String())
	}
}

func TestRunJobsArgValidation(t *testing.T) {
	c := testBQClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(bigquery.JobList{
			Jobs: []*bigquery.JobListJobs{{
				JobReference: &bigquery.JobReference{ProjectId: "proj", JobId: "j1"},
				State:        "DONE",
			}},
		})
	})

	var out, errBuf bytes.Buffer
	g := &globals{stdout: &out, stderr: &errBuf}

	if err := runJobs(context.Background(), g, c, []string{"unexpected"}); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("runJobs extra arg: err=%v, want usage error", err)
	}

	if err := runJobs(context.Background(), g, c, []string{"-n", "5"}); err != nil || !strings.Contains(out.String(), "j1") {
		t.Fatalf("runJobs valid: err=%v out=%q", err, out.String())
	}
}

func TestRunQueryRowsValidationAndExecution(t *testing.T) {
	c := testBQClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2")

		if r.Method == http.MethodPost && path == "/projects/proj/queries" {
			_, _ = w.Write([]byte(`{"kind":"bigquery#queryResponse","jobComplete":true,"totalRows":"2","schema":{"fields":[{"name":"n","type":"INTEGER"}]},"rows":[{"f":[{"v":"1"}]},{"f":[{"v":"2"}]}],"statementType":"SELECT"}`))

			return
		}

		http.NotFound(w, r)
	})

	var out, errBuf bytes.Buffer
	g := &globals{stdout: &out, stderr: &errBuf}

	if err := runQuery(context.Background(), g, c, []string{"-rows", "-1", "SELECT 1"}); err == nil || !strings.Contains(err.Error(), "non-negative") {
		t.Fatalf("runQuery -rows -1: err=%v, want non-negative error", err)
	}

	if err := runQuery(context.Background(), g, c, []string{"-rows", "1", "SELECT 1"}); err != nil {
		t.Fatalf("runQuery -rows 1: %v", err)
	}

	if got := strings.TrimSpace(out.String()); got != `{"n":"1"}` {
		t.Fatalf("runQuery output = %q, want 1 row", got)
	}

	// Control: -rows 0 succeeds and prints no rows.
	out.Reset()

	if err := runQuery(context.Background(), g, c, []string{"-rows", "0", "SELECT 1"}); err != nil || out.Len() != 0 {
		t.Fatalf("runQuery -rows 0: err=%v out=%q", err, out.String())
	}
}

func TestSQLArgStdinBound(t *testing.T) {
	// Missing args returns usage error.
	if _, err := sqlArgFrom(nil, strings.NewReader("")); err == nil {
		t.Fatal("expected usage error for empty args")
	}

	// Inline SQL joins args.
	if got, err := sqlArgFrom([]string{"SELECT", "1"}, strings.NewReader("")); err != nil || got != "SELECT 1" {
		t.Fatalf("inline: got=%q err=%v", got, err)
	}

	// Control: exact MaxQueryBytes on stdin succeeds.
	at := strings.Repeat("a", store.MaxQueryBytes)
	if got, err := sqlArgFrom([]string{"-"}, strings.NewReader(at)); err != nil || len(got) != store.MaxQueryBytes {
		t.Fatalf("at MaxQueryBytes: len=%d err=%v", len(got), err)
	}

	// One byte over MaxQueryBytes on stdin fails with limit error.
	over := strings.NewReader(at + "x")
	if _, err := sqlArgFrom([]string{"-"}, over); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("over MaxQueryBytes: err=%v, want limit error", err)
	}
}

func TestHelpers(t *testing.T) {
	if got := humanBytes(512); got != "512 B" {
		t.Errorf("humanBytes(512) = %q", got)
	}

	if got := humanBytes(2048); got != "2.0 KiB" {
		t.Errorf("humanBytes(2048) = %q", got)
	}

	if got := joinInts([]int64{1, 2, 3}); got != "1,2,3" {
		t.Errorf("joinInts = %q", got)
	}
}

// TestJobsWithoutStartOrStatus: jobs prints no duration for a job that
// never started, and job handles a reply without a status.
func TestJobsWithoutStartOrStatus(t *testing.T) {
	const endMillis = 1796880000000 // ~2026-12-10
	c := testBQClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2")
		switch path {
		case "/projects/proj/jobs":
			_ = json.NewEncoder(w).Encode(bigquery.JobList{
				Jobs: []*bigquery.JobListJobs{{
					JobReference: &bigquery.JobReference{ProjectId: "proj", JobId: "queued_cancelled_1"},
					State:        "DONE",
					ErrorResult:  &bigquery.ErrorProto{Reason: "stopped", Message: "Job cancelled while pending"},
					Statistics: &bigquery.JobStatistics{
						CreationTime: endMillis - 1500,
						StartTime:    0, // never started executing
						EndTime:      endMillis,
					},
				}},
			})
		case "/projects/proj/jobs/no_status_job":
			// Valid JSON response where Status is omitted/nil while Statistics.Query is present.
			_ = json.NewEncoder(w).Encode(bigquery.Job{
				JobReference: &bigquery.JobReference{ProjectId: "proj", JobId: "no_status_job"},
				Statistics: &bigquery.JobStatistics{
					Query: &bigquery.JobStatistics2{StatementType: "SELECT"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})

	var out, errBuf bytes.Buffer
	g := &globals{stdout: &out, stderr: &errBuf}
	if err := runJobs(context.Background(), g, c, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "499133h") {
		t.Errorf("runJobs computed epoch-based ~57-year duration when StartTime==0:\n%s", out.String())
	}

	out.Reset()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("runJob panicked when job.Status is nil: %v", r)
		}
	}()
	_ = runJob(context.Background(), g, c, []string{"no_status_job"})
}
