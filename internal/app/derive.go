package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// derivePrefix starts the comment line of a derived-column job's SQL;
// History and Runs label such jobs from it (DeriveLabel).
const derivePrefix = "-- bqui: add column "

// Errors of adding a derived column on the server.
var (
	ErrDeriveDeclined  = errors.New("add column not run")
	ErrDeriveResources = errors.New("adding the column on the server ran out of resources; try a smaller result or filter the query")
)

// DeriveSQL is the pipe-syntax query that appends a derived column to a
// job's destination result table. The first line names the alias and source
// job for History and Runs.
func DeriveSQL(job bq.JobRef, table bq.TableRef, spec sqlorder.ExtendSpec) string {
	var b strings.Builder

	fmt.Fprintf(&b, "%s%s to job %s:%s.%s\nFROM %s\n%s",
		derivePrefix, commentText(spec.Alias), commentText(job.Project), commentText(job.Location),
		commentText(job.JobID), table.SQL(),
		sqlorder.ExtendClause(spec, false))

	if len(spec.OrderBy) > 0 {
		b.WriteByte('\n')
		b.WriteString(sqlorder.OrderByClause(spec.OrderBy, false))
	}

	return b.String()
}

// IsDerive reports whether sql is a derived-column job's query (DeriveSQL).
func IsDerive(sql string) bool {
	_, ok := DeriveLabel(sql)

	return ok
}

// DeriveLabel reads the comment line of a derived-column job's SQL:
// "Add <alias> to <job id>". It reads at most 256 bytes; ok is false for
// any other SQL.
func DeriveLabel(sql string) (label string, ok bool) {
	head := sql[:min(len(sql), 256)]

	line, _, found := strings.Cut(head, "\n")
	if !found || !strings.HasPrefix(line, derivePrefix) {
		return "", false
	}

	alias, ref, ok1 := strings.Cut(strings.TrimPrefix(line, derivePrefix), " to job ")
	jobID := ref[strings.LastIndex(ref, ".")+1:]
	ok2 := strings.Contains(ref, ".")

	if !ok1 || !ok2 || alias == "" || jobID == "" {
		return "", false
	}

	return "Add " + alias + " to " + jobID, true
}

// DeriveEligibility reports whether a derived column can be added to in.Col
// from the current run's result table. It is pure.
func DeriveEligibility(in TierInput) (ok bool, reason string) {
	if in.Col.Repeated || !in.Col.Numeric() {
		return false, ""
	}

	switch {
	case in.Kind == RunKindPreview:
		return false, "Adding a column needs a query result"
	case in.Dest == nil:
		return false, "Adding a column needs a query's result table"
	case in.DestKnown && in.DestGone:
		return false, ReasonExpired
	case in.Total > MaxServerSortRows || (in.DestKnown && in.DestRows > MaxServerSortRows):
		return false, "Adding a column needs at most " + CountInt(MaxServerSortRows) + " rows"
	default:
		return true, ""
	}
}

// DeriveRequest adds a derived column to a finished query's result table.
type DeriveRequest struct {
	Job            bq.JobRef
	Table          bq.TableRef
	Spec           sqlorder.ExtendSpec
	Project        string
	MaxBytesBilled int64
	Labels         map[string]string
	Confirm        func(billed int64) bool
}

// PrepareDerive dry-runs the derived-column query, enforces MaxBytesBilled,
// and asks Confirm from ResortConfirmBytes on. Call off the main thread.
func (rn *Runner) PrepareDerive(ctx context.Context, req DeriveRequest) (bq.QueryRequest, error) {
	sql := DeriveSQL(req.Job, req.Table, req.Spec)
	q := bq.QueryRequest{
		SQL: sql, Project: req.Project, Location: req.Job.Location,
		MaxBytesBilled: req.MaxBytesBilled, Labels: req.Labels,
	}

	dry := q
	dry.DryRun = true

	est, err := rn.opts.Backend.Query(ctx, dry)
	if err != nil {
		return bq.QueryRequest{}, DeriveFailure(err)
	}

	billed := max(est.BytesBilled, est.BytesProc)

	if req.MaxBytesBilled > 0 && billed > req.MaxBytesBilled {
		return bq.QueryRequest{}, fmt.Errorf("adding the column on the server would bill about %s, over the limit of %s",
			Bytes(billed), Bytes(req.MaxBytesBilled))
	}

	if billed >= ResortConfirmBytes && (req.Confirm == nil || !req.Confirm(billed)) {
		return bq.QueryRequest{}, ErrDeriveDeclined
	}

	if err := ctx.Err(); err != nil {
		return bq.QueryRequest{}, err
	}

	q.RequireJob = true

	return q, nil
}

// DeriveFailure explains a failed derived-column job's error.
func DeriveFailure(err error) error {
	var qe *bq.QueryError

	switch {
	case bq.IsNotFound(err) || errors.Is(err, ErrFakeNotFound):
		return ErrResultExpired
	case errors.As(err, &qe) && qe.Reason == "resourcesExceeded":
		return ErrDeriveResources
	case errors.As(err, &qe) && qe.Status == 404:
		return ErrResultExpired
	}

	return err
}
