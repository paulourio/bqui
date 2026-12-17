package bq

import (
	"context"
	"fmt"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
)

// JobRef identifies a job.
type JobRef struct {
	Project  string `json:"projectId"`
	JobID    string `json:"jobId"`
	Location string `json:"location,omitempty"`
}

func jobRefFrom(r *bigquery.JobReference) *JobRef {
	if r == nil || r.JobId == "" {
		return nil
	}

	return &JobRef{Project: r.ProjectId, JobID: r.JobId, Location: r.Location}
}

// UsageJobFields is the partial-response selector for usage syncs: only job
// identity, state, dry-run flag, timestamps, parent ID, slot time and bytes
// billed, omitting SQL text and query plans.
const UsageJobFields = "nextPageToken,jobs(id,jobReference(projectId,jobId,location),state,configuration(dryRun),statistics(creationTime,totalSlotMs,parentJobId,query(totalBytesBilled)))"

// HistoryJobFields is the partial-response selector for History and Telescope
// jobs.list calls: every field app.JobRowFromList reads, omitting unused load,
// copy, extract, query-parameter and schema payloads while keeping
// projection=full's user_email, labels and SQL text.
const HistoryJobFields = "nextPageToken,jobs(user_email,state,jobReference(projectId,jobId,location),errorResult(message),configuration(jobType,labels,query(query)),statistics(creationTime,startTime,endTime,totalSlotMs,parentJobId,query(totalBytesProcessed,statementType,cacheHit)))"

// JobFilter selects jobs for ListJobs.
type JobFilter struct {
	Project     string
	AllUsers    bool
	States      []string // "pending", "running", "done"
	MinCreation time.Time
	MaxCreation time.Time
	ParentJobID string
	Limit       int // 0 means one page of 100
	PageToken   string
	Fields      string // optional Google API partial-response fields selector
}

// JobPage is one page of jobs.list (projection=full).
type JobPage struct {
	Jobs          []*bigquery.JobListJobs
	NextPageToken string
}

const defaultJobPage = 100

// ListJobs returns one page of jobs, newest first.
func (c *Client) ListJobs(ctx context.Context, f JobFilter) (*JobPage, error) {
	project, err := c.projectOr(f.Project)
	if err != nil {
		return nil, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = defaultJobPage
	}

	call := c.svc.Jobs.List(project).Projection("full").AllUsers(f.AllUsers).MaxResults(int64(limit)).Context(ctx)
	if len(f.States) > 0 {
		call = call.StateFilter(f.States...)
	}

	if !f.MinCreation.IsZero() {
		call = call.MinCreationTime(nonNegativeUnixMilli(f.MinCreation))
	}

	if !f.MaxCreation.IsZero() {
		call = call.MaxCreationTime(nonNegativeUnixMilli(f.MaxCreation))
	}

	if f.ParentJobID != "" {
		call = call.ParentJobId(f.ParentJobID)
	}

	if f.PageToken != "" {
		call = call.PageToken(f.PageToken)
	}

	if f.Fields != "" {
		call = call.Fields(googleapi.Field(f.Fields))
	}

	resp, err := call.Do()
	if err != nil {
		return nil, fmt.Errorf("bq: list jobs %s: %w", project, err)
	}

	return &JobPage{Jobs: resp.Jobs, NextPageToken: resp.NextPageToken}, nil
}

// GetJob returns full job metadata, including statistics.query.queryPlan.
func (c *Client) GetJob(ctx context.Context, ref JobRef) (*bigquery.Job, error) {
	call := c.svc.Jobs.Get(ref.Project, ref.JobID).Context(ctx)
	if loc := firstNonEmpty(ref.Location, c.location); loc != "" {
		call = call.Location(loc)
	}

	job, err := call.Do()
	if err != nil {
		return nil, fmt.Errorf("bq: get job %s: %w", ref.JobID, err)
	}

	return job, nil
}

// CancelJob requests cancellation; BigQuery cancels asynchronously.
func (c *Client) CancelJob(ctx context.Context, ref JobRef) error {
	call := c.svc.Jobs.Cancel(ref.Project, ref.JobID).Context(ctx)
	if loc := firstNonEmpty(ref.Location, c.location); loc != "" {
		call = call.Location(loc)
	}

	if _, err := call.Do(); err != nil {
		return fmt.Errorf("bq: cancel job %s: %w", ref.JobID, err)
	}

	return nil
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}

	return ""
}

func nonNegativeUnixMilli(t time.Time) uint64 {
	if !t.After(time.Unix(0, 0)) {
		return 0
	}

	return uint64(t.UnixMilli())
}
