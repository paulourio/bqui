package app

import (
	"context"
	"errors"
	"math"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// A CREATE TABLE … AS SELECT (TEMP and OR REPLACE included) shows the
// rows of the table it created, under its statement summary (user
// decision 2026-12-06), standalone or as a script's statement. Other DDL
// and DML keep the summary alone.

// ReasonCreatedTable refuses a sort edit of a created table's rows: an
// ORDER BY in the CTAS would not order the stored table.
const ReasonCreatedTable = "a created table keeps no order"

// ShowsCreatedRows reports a statement type whose created table's rows
// show in Results.
func ShowsCreatedRows(statementType string) bool { return statementType == "CREATE_TABLE_AS_SELECT" }

// CreatedTable is the table a CTAS job created (nil: none, or not a
// CTAS).
func CreatedTable(sum *StatementSummary, job *bigquery.Job) *bq.TableRef {
	if sum == nil || !ShowsCreatedRows(sum.Statement) {
		return nil
	}

	q := queryStats(job)
	if q == nil || q.DdlTargetTable == nil {
		return nil
	}

	t := q.DdlTargetTable

	return &bq.TableRef{Project: t.ProjectId, Dataset: t.DatasetId, Table: t.TableId}
}

// createdRows reads the rows of the table a CTAS created, as a preview
// reads a table (Storage Read API, else tabledata.list), the summary
// staying above them. A table that cannot be read leaves the summary
// alone with the reason (RowsNote), never an empty grid.
func (rn *Runner) createdRows(ctx context.Context, r *Run, ref bq.TableRef) error {
	unreadable := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		note := "The created table's rows can't be read: " + err.Error()
		if bq.IsNotFound(err) || errors.Is(err, ErrFakeNotFound) {
			note = "The created table is gone (dropped or expired), so its rows can't be shown."
		}

		r.update(func(s *RunSnapshot) {
			s.ResultTable = nil

			if s.Summary != nil {
				sum := *s.Summary
				sum.RowsNote = note
				s.Summary = &sum
			}
		})

		return nil
	}

	if rn.opts.Metadata == nil {
		return nil
	}

	t, err := rn.opts.Metadata.GetTable(ctx, ref)
	if err != nil {
		return unreadable(err)
	}

	if !hasColumns(t) {
		return nil
	}

	r.update(func(s *RunSnapshot) { s.ResultTable = &ref })

	fields := results.FieldsFromREST(t.Schema.Fields)

	lister, canList := rn.opts.Metadata.(tableLister)

	switch {
	case rn.opts.Storage != nil:
		err = rn.storageResult(ctx, r, fields, ref, 0)
	case canList:
		err = rn.listedRows(ctx, r, fields, t.Schema.Fields, lister, ref)
	default:
		r.update(func(s *RunSnapshot) { s.ResultTable = nil })

		return nil
	}

	if err != nil && r.Snapshot().Grid == nil {
		return unreadable(err)
	}

	return err
}

// listedRows reads a whole table over tabledata.list, paged as the grid
// asks for rows, as a query's result pages (not capped like a preview).
func (rn *Runner) listedRows(ctx context.Context, r *Run, fields []results.Field, schema []*bigquery.TableFieldSchema,
	lister tableLister, ref bq.TableRef,
) error {
	page, err := lister.ListRowsRaw(ctx, ref, "", restPageRows)
	if err != nil {
		return err
	}

	r.update(func(s *RunSnapshot) { s.TotalRows = int64(min(page.TotalRows, math.MaxInt64)) })

	next := func(ctx context.Context, token string, maxRows int64) (*bq.RawPage, error) {
		return lister.ListRowsRaw(ctx, ref, token, maxRows)
	}

	return rn.restResult(ctx, r, fields, schema, next, page.Rows, page.PageToken)
}
