package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// ResortConfirmBytes is the dry-run estimate from which a server sort
// asks before it runs (S2).
const ResortConfirmBytes = 1 << 30

// resortPrefix starts the comment line of a re-sort job's SQL; History
// and Runs label such jobs from it (ResortLabel).
const resortPrefix = "-- bqui: re-sort of job "

// Errors of a server sort.
var (
	// ErrResortDeclined reports a sort the user declined at the cost
	// question.
	ErrResortDeclined = errors.New("sort not run")
	// ErrResultExpired reports a job whose result table is gone.
	ErrResultExpired = errors.New(strings.ToLower(ReasonExpired[:1]) + ReasonExpired[1:])
	// ErrResortResources reports a sort job out of resources.
	ErrResortResources = errors.New("sorting on the server ran out of resources; sort a smaller result or filter the query")
)

// TableProbe is a result table's size, or that it is gone.
type TableProbe struct {
	Rows, Bytes int64
	Gone        bool
}

// ProbeTable reads a job's result table size (one tables.get); a missing
// table reads as Gone. Call it off the main thread.
func (rn *Runner) ProbeTable(ctx context.Context, ref bq.TableRef) (TableProbe, error) {
	if rn.opts.Metadata == nil {
		return TableProbe{}, errors.New("no metadata backend")
	}

	t, err := rn.opts.Metadata.GetTable(ctx, ref)

	switch {
	case bq.IsNotFound(err) || errors.Is(err, ErrFakeNotFound):
		return TableProbe{Gone: true}, nil
	case err != nil:
		return TableProbe{}, err
	}

	return TableProbe{Rows: int64(t.NumRows), Bytes: t.NumBytes}, nil //nolint:gosec // row counts fit int64
}

// ResortSQL is the query that re-sorts a job's result table by col:
// BigQuery's default NULL order (ASC puts NULLs first, DESC last), as
// the grid sorts. The first line names the job and the key for History.
func ResortSQL(job bq.JobRef, table bq.TableRef, col results.Column, desc bool) string {
	dir := "ASC"
	if desc {
		dir = "DESC"
	}

	path := quotePath(col.Name)

	//nolint:unqueryvet // a re-sort reads back every column the job returned
	return fmt.Sprintf("%s%s:%s.%s by %s %s\nSELECT * FROM %s ORDER BY %s %s",
		resortPrefix, commentText(job.Project), commentText(job.Location), commentText(job.JobID),
		commentText(col.Name), dir, table.SQL(), path, dir)
}

// commentText keeps s on the line of the -- comment it goes into: a line
// break would end the comment and run the rest as SQL.
var commentText = strings.NewReplacer("\r", " ", "\n", " ").Replace

// quotePath backticks each part of a dotted leaf name.
func quotePath(name string) string {
	parts := strings.Split(name, ".")
	for i, p := range parts {
		parts[i] = sqlorder.QuoteIdent(p)
	}

	return strings.Join(parts, ".")
}

// ResortRequest is a server sort of a finished query's results.
type ResortRequest struct {
	Job            bq.JobRef
	Table          bq.TableRef // the job's result table
	Col            results.Column
	Desc           bool
	Project        string            // billing project
	MaxBytesBilled int64             // 0: none
	Labels         map[string]string // the query's job labels (bqlang config)
	// Confirm is asked, off the main thread, when the estimate reaches
	// ResortConfirmBytes; false declines.
	Confirm func(billed int64) bool
}

// PrepareResort dry-runs the sort query, refuses it over the byte limit
// and asks Confirm from ResortConfirmBytes on; it returns the query to
// Start. Call it off the main thread: the dry run waits on BigQuery.
func (rn *Runner) PrepareResort(ctx context.Context, req ResortRequest) (bq.QueryRequest, error) {
	sql := ResortSQL(req.Job, req.Table, req.Col, req.Desc)
	q := bq.QueryRequest{
		SQL: sql, Project: req.Project, Location: req.Job.Location, MaxBytesBilled: req.MaxBytesBilled, Labels: req.Labels,
	}

	dry := q
	dry.DryRun = true

	est, err := rn.opts.Backend.Query(ctx, dry)
	if err != nil {
		return bq.QueryRequest{}, resortError(err)
	}

	billed := max(est.BytesBilled, est.BytesProc)

	if req.MaxBytesBilled > 0 && billed > req.MaxBytesBilled {
		return bq.QueryRequest{}, fmt.Errorf("sorting on the server would bill about %s, over the limit of %s",
			Bytes(billed), Bytes(req.MaxBytesBilled))
	}

	if billed >= ResortConfirmBytes && (req.Confirm == nil || !req.Confirm(billed)) {
		return bq.QueryRequest{}, ErrResortDeclined
	}

	if err := ctx.Err(); err != nil {
		return bq.QueryRequest{}, err // cancelled while asking
	}

	q.RequireJob = true

	return q, nil
}

// Resort is PrepareResort, then Start: the sort job as a normal run.
func (rn *Runner) Resort(ctx context.Context, req ResortRequest) (*Run, error) {
	q, err := rn.PrepareResort(ctx, req)
	if err != nil {
		return nil, err
	}

	return rn.Start(q), nil
}

// ResortFailure explains a failed sort job's error.
func ResortFailure(err error) error { return resortError(err) }

func resortError(err error) error {
	var qe *bq.QueryError

	switch {
	case bq.IsNotFound(err) || errors.Is(err, ErrFakeNotFound):
		return ErrResultExpired
	case errors.As(err, &qe) && qe.Reason == "resourcesExceeded":
		return ErrResortResources
	case errors.As(err, &qe) && qe.Status == 404:
		return ErrResultExpired
	}

	return err
}
