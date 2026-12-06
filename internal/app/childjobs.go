package app

import (
	"context"
	"slices"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Bounds of a child-job scan.
const (
	// MaxChildJobs bounds the child jobs one scan reads. They come newest
	// first, so a script with more statements than this loses its oldest
	// ones; the callers say so (ErrTempCap, Script.Cut).
	MaxChildJobs = 1000
	childJobPage = 100
)

// eachChild visits parent's child jobs newest first until visit returns
// true, they run out, or MaxChildJobs were read; cut reports the cap with
// children left.
func eachChild(ctx context.Context, be JobsBackend, parent bq.JobRef, visit func(*bigquery.JobListJobs) bool) (cut bool, err error) {
	token := ""

	for read := 0; read < MaxChildJobs; {
		page, err := be.ListJobs(ctx, bq.JobFilter{
			Project: parent.Project, ParentJobID: parent.JobID, Limit: min(childJobPage, MaxChildJobs-read), PageToken: token,
		})
		if err != nil {
			return false, err
		}

		if slices.ContainsFunc(page.Jobs, visit) {
			return false, nil
		}

		read += len(page.Jobs)
		token = page.NextPageToken

		if token == "" || len(page.Jobs) == 0 {
			return false, nil
		}
	}

	return true, nil
}

// IsScriptJob reports a script's parent job: it has child jobs, or
// BigQuery calls its statement a SCRIPT (before its first child starts).
func IsScriptJob(j *bigquery.Job) bool {
	if j == nil || j.Statistics == nil {
		return false
	}

	st := j.Statistics

	return st.NumChildJobs > 0 || st.Query != nil && st.Query.StatementType == "SCRIPT"
}
