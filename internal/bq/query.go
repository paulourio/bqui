package bq

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
)

// ErrQueryFailed matches errors BigQuery reports for a query (QueryError).
var ErrQueryFailed = errors.New("bq: query failed")

const (
	jobCreationOptional = "JOB_CREATION_OPTIONAL"
	jobCreationRequired = "JOB_CREATION_REQUIRED"

	defaultInlineRows = 1000
	firstWait         = 10 * time.Second
	pollWait          = 10 * time.Second
	minPollInterval   = 200 * time.Millisecond
)

// QueryRequest describes one query run.
type QueryRequest struct {
	SQL            string
	Project        string // billing project; defaults to the client's
	Location       string
	DefaultDataset *DatasetRef
	DryRun         bool
	MaxBytesBilled int64
	Labels         map[string]string
	// MaxInlineRows caps rows returned in the first page (0 = 1000).
	MaxInlineRows int64
	// RequireJob forces a job (needed for query plans of fast queries).
	RequireJob bool
	// SkipJobRows is set by callers that read a job's results from its
	// destination table (Storage Read API): when BigQuery creates a job,
	// the inline rows are dropped once they cannot be the whole result or
	// are slow to arrive (they stream at ~0.3 MB/s), and polls ask for
	// none. QueryResult.RowsSkipped reports it. Jobless answers keep their
	// rows.
	SkipJobRows bool
	// Session mode: CreateSession starts a session; SessionID joins one.
	CreateSession bool
	SessionID     string
	// OnProgress, if set, receives job snapshots while the query runs.
	OnProgress func(*bigquery.Job)
	// OnJob, if set, receives the job reference as soon as it is known (to
	// allow cancellation while the query runs).
	OnJob func(JobRef)
}

// QueryResult is the outcome of a completed query.
type QueryResult struct {
	Job         *JobRef // nil when BigQuery answered without creating a job
	QueryID     string
	Schema      *bigquery.TableSchema
	TotalRows   uint64
	RawRows     []byte    // first page's "rows" JSON as sent (RowDecoder); nil when absent or skipped
	RowsSkipped bool      // the first page was not read (QueryRequest.SkipJobRows)
	PageToken   string    // more rows via getQueryResults
	Destination *TableRef // anonymous or explicit result table
	CacheHit    bool
	DryRun      bool
	Statement   string // SELECT, INSERT, CREATE_TABLE, SCRIPT, ...
	BytesProc   int64
	BytesBilled int64
	SlotMs      int64
	DMLAffected int64
	DML         *bigquery.DmlStatistics // jobs.query's dmlStats (nil when absent)
	SessionID   string
	JobDetails  *bigquery.Job // full job (statistics, plan) when a job exists
	Elapsed     time.Duration
	// CreationReason explains why a job was created in optional mode.
	CreationReason string
}

// Query runs a query to completion and returns its first page of rows.
func (c *Client) Query(ctx context.Context, req QueryRequest) (*QueryResult, error) {
	project, err := c.projectOr(req.Project)
	if err != nil {
		return nil, err
	}

	started := time.Now()

	resp, rawRows, skipped, err := c.postQuery(ctx, project, c.queryRequest(req), req.SkipJobRows)
	if err != nil {
		if qe, ok := queryErrorOf(err); ok {
			return nil, qe // already reads "bq: query failed: …"
		}

		return nil, fmt.Errorf("bq: query: %w", err)
	}

	res := fromQueryResponse(resp)
	res.RawRows, res.DryRun, res.RowsSkipped = rawRows, req.DryRun, skipped

	if res.Job != nil && req.OnJob != nil {
		req.OnJob(*res.Job)
	}

	if err := queryErrorFromProtos(resp.Errors); err != nil && resp.JobComplete {
		return res, err
	}

	// Skipped rows end the read, so metadata sent after them (the
	// schema, when a response puts it last) is lost: a poll without rows
	// brings it back.
	if !res.DryRun && (!resp.JobComplete || res.RowsSkipped && res.Schema == nil) {
		if err := c.waitForResults(ctx, req, res); err != nil {
			return res, err
		}
	}

	if res.Job != nil && !res.DryRun {
		if err := c.attachJob(ctx, res); err != nil {
			return res, err
		}
	}

	res.Elapsed = time.Since(started)

	return res, nil
}

func (c *Client) queryRequest(req QueryRequest) *bigquery.QueryRequest {
	legacy := false
	rows := req.MaxInlineRows

	if rows <= 0 {
		rows = defaultInlineRows
	}

	mode := jobCreationOptional
	if req.RequireJob || req.CreateSession || req.SessionID != "" {
		mode = jobCreationRequired
	}

	qr := &bigquery.QueryRequest{
		Query:              req.SQL,
		UseLegacySql:       &legacy,
		JobCreationMode:    mode,
		TimeoutMs:          firstWait.Milliseconds(),
		MaxResults:         rows,
		Location:           firstNonEmpty(req.Location, c.location),
		DryRun:             req.DryRun,
		MaximumBytesBilled: req.MaxBytesBilled,
		Labels:             req.Labels,
		CreateSession:      req.CreateSession,
		RequestId:          requestID(),
		FormatOptions:      &bigquery.DataFormatOptions{UseInt64Timestamp: true},
	}

	if req.DefaultDataset != nil {
		qr.DefaultDataset = &bigquery.DatasetReference{ProjectId: req.DefaultDataset.Project, DatasetId: req.DefaultDataset.Dataset}
	}

	if req.SessionID != "" {
		qr.ConnectionProperties = []*bigquery.ConnectionProperty{{Key: "session_id", Value: req.SessionID}}
	}

	return qr
}

func fromQueryResponse(resp *bigquery.QueryResponse) *QueryResult {
	res := &QueryResult{
		Job:         jobRefFrom(resp.JobReference),
		QueryID:     resp.QueryId,
		Schema:      resp.Schema,
		TotalRows:   resp.TotalRows,
		PageToken:   resp.PageToken,
		CacheHit:    resp.CacheHit,
		Statement:   resp.StatementType,
		BytesProc:   resp.TotalBytesProcessed,
		BytesBilled: resp.TotalBytesBilled,
		SlotMs:      resp.TotalSlotMs,
		DMLAffected: resp.NumDmlAffectedRows,
		DML:         resp.DmlStats,
	}

	if resp.SessionInfo != nil {
		res.SessionID = resp.SessionInfo.SessionId
	}

	if resp.JobCreationReason != nil {
		res.CreationReason = resp.JobCreationReason.Code
	}

	return res
}

// completeResult fills res from the final poll of a job, read with rows
// inline rows at most. Polls stay generic (a raw poll would have to keep
// errors, cacheHit and the DML counts), so their rows are encoded once.
func completeResult(res *QueryResult, qr *bigquery.GetQueryResultsResponse, rows int64) error {
	if err := queryErrorFromProtos(qr.Errors); err != nil {
		return err
	}

	res.RawRows = nil

	if qr.Rows != nil {
		raw, err := EncodeRows(qr.Rows)
		if err != nil {
			return err
		}

		res.RawRows = raw
	}

	res.Schema, res.PageToken = qr.Schema, qr.PageToken
	res.TotalRows, res.CacheHit = qr.TotalRows, qr.CacheHit
	res.BytesProc, res.DMLAffected = qr.TotalBytesProcessed, qr.NumDmlAffectedRows
	res.RowsSkipped = rows == 0 && qr.TotalRows > 0

	return nil
}

// waitForResults long-polls getQueryResults until the job completes.
func (c *Client) waitForResults(ctx context.Context, req QueryRequest, res *QueryResult) error {
	if res.Job == nil {
		return fmt.Errorf("%w: incomplete query without a job reference", ErrQueryFailed)
	}

	rows := rowsOrDefault(req.MaxInlineRows)
	if req.SkipJobRows {
		rows = 0 // read from the destination table
	}

	for {
		pollStart := time.Now()

		qr, err := c.pollResults(ctx, *res.Job, rows)
		if err != nil {
			return err
		}

		if qr.JobComplete {
			return completeResult(res, qr, rows)
		}

		if req.OnProgress != nil {
			if job, err := c.GetJob(ctx, *res.Job); err == nil {
				req.OnProgress(job)
			}
		}

		if err := ctx.Err(); err != nil {
			return fmt.Errorf("bq: wait for %s: %w", res.Job.JobID, err)
		}

		if wait := minPollInterval - time.Since(pollStart); wait > 0 {
			timer := time.NewTimer(wait)

			select {
			case <-ctx.Done():
				timer.Stop()

				return fmt.Errorf("bq: wait for %s: %w", res.Job.JobID, ctx.Err())
			case <-timer.C:
			}
		}
	}
}

// pollResults long-polls getQueryResults once. A failed job comes back as
// an HTTP error, returned as a *QueryError.
func (c *Client) pollResults(ctx context.Context, job JobRef, rows int64) (*bigquery.GetQueryResultsResponse, error) {
	call := c.svc.Jobs.GetQueryResults(job.Project, job.JobID).
		TimeoutMs(pollWait.Milliseconds()).
		MaxResults(rows).
		FormatOptionsUseInt64Timestamp(true).
		Context(ctx)
	if job.Location != "" {
		call = call.Location(job.Location)
	}

	qr, err := call.Do()
	if err != nil {
		if qe, ok := queryErrorOf(err); ok {
			return nil, qe
		}

		return nil, fmt.Errorf("bq: get query results %s: %w", job.JobID, err)
	}

	return qr, nil
}

// attachJob loads full job metadata (statistics, plan, destination).
func (c *Client) attachJob(ctx context.Context, res *QueryResult) error {
	job, err := c.GetJob(ctx, *res.Job)
	if err != nil {
		return err
	}

	res.JobDetails = job

	if job.Status != nil && job.Status.ErrorResult != nil {
		return JobError(job.Status.ErrorResult)
	}

	if job.Configuration != nil && job.Configuration.Query != nil && job.Configuration.Query.DestinationTable != nil {
		d := job.Configuration.Query.DestinationTable
		res.Destination = &TableRef{Project: d.ProjectId, Dataset: d.DatasetId, Table: d.TableId}
	}

	if res.CreationReason == "" && job.JobCreationReason != nil {
		res.CreationReason = job.JobCreationReason.Code
	}

	if res.QueryID == "" {
		res.QueryID = res.Job.JobID // a job's query id is its job id
	}

	if st := job.Statistics; st != nil {
		applyJobStatistics(res, st)
	}

	return nil
}

func applyJobStatistics(res *QueryResult, st *bigquery.JobStatistics) {
	res.SlotMs = st.TotalSlotMs

	if q := st.Query; q != nil {
		res.Statement = q.StatementType
		res.BytesBilled = q.TotalBytesBilled
		res.CacheHit = q.CacheHit

		if res.BytesProc == 0 {
			res.BytesProc = q.TotalBytesProcessed
		}

		if res.DML == nil {
			res.DML = q.DmlStats
		}

		if res.DMLAffected == 0 {
			res.DMLAffected = q.NumDmlAffectedRows
		}
	}

	if st.SessionInfo != nil && res.SessionID == "" {
		res.SessionID = st.SessionInfo.SessionId
	}
}

// ResultPage fetches a further page of a job's results.
func (c *Client) ResultPage(ctx context.Context, job JobRef, pageToken string, maxRows int64) (*bigquery.GetQueryResultsResponse, error) {
	call := c.svc.Jobs.GetQueryResults(job.Project, job.JobID).
		PageToken(pageToken).
		MaxResults(rowsOrDefault(maxRows)).
		FormatOptionsUseInt64Timestamp(true).
		Context(ctx)
	if job.Location != "" {
		call = call.Location(job.Location)
	}

	resp, err := call.Do()
	if err != nil {
		return nil, pageError(job, err)
	}

	if err := queryErrorFromProtos(resp.Errors); err != nil && resp.JobComplete {
		return nil, fmt.Errorf("bq: result page %s: %w", job.JobID, err)
	}

	return resp, nil
}

// pageError wraps a failed page request, as a *QueryError when BigQuery
// answered with an HTTP error.
func pageError(job JobRef, err error) error {
	if qe, ok := queryErrorOf(err); ok {
		err = qe
	}

	return fmt.Errorf("bq: result page %s: %w", job.JobID, err)
}

// rowsOrDefault is a page size, defaultInlineRows when not positive.
func rowsOrDefault(v int64) int64 {
	if v > 0 {
		return v
	}

	return defaultInlineRows
}

// requestID returns a random RFC 4122 v4 UUID so retried jobs.query calls
// are idempotent.
func requestID() string {
	var b [16]byte

	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
