package app

import (
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// A finished script has no plan of its own, yet Exec Details and Exec
// Graph list its statements: JobPlan stays on. A finished single
// statement without stages keeps them off.
func TestControlsScript(t *testing.T) {
	script := &bigquery.Job{Statistics: &bigquery.JobStatistics{
		NumChildJobs: 4, Query: &bigquery.JobStatistics2{StatementType: "SCRIPT"},
	}}
	single := &bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{StatementType: "SELECT"}}}

	for _, tc := range []struct {
		job  *bigquery.Job
		want bool
	}{{script, true}, {single, false}, {nil, false}} {
		snap := RunSnapshot{Kind: RunKindQuery, State: RunDone, JobDetails: tc.job}
		if got := ControlsFor(ControlInputs{Run: &snap}).JobPlan; got != tc.want {
			t.Errorf("job %+v: JobPlan %v, want %v", tc.job, got, tc.want)
		}
	}
}
