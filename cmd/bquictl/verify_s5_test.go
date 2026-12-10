package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// S5-12: cmd/bquictl runJobs omits `st.StartTime > 0` before computing
// `st.EndTime - st.StartTime` (printing ~56-year durations for jobs cancelled
// or rejected while queued) and panics on nil JobReference or nil job.Status.
func TestReproBquictlZeroStartTimeAndNilDerefs(t *testing.T) {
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
