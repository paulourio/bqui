package app

import (
	"context"
	"errors"
	"math"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// A CREATE TABLE … AS SELECT (TEMP and OR REPLACE included) can show
// the rows of the table it created, under its statement summary,
// standalone or as a script's statement. They are read only when asked
// for (Load Rows: LoadCreatedRows), never when the statement finishes
// (user decision 2026-12-07); a CTAS that skipped (IF NOT EXISTS on a
// table that exists) created nothing to read. Other DDL and DML keep the
// summary alone.

// ReasonCreatedTable refuses a sort edit of a created table's rows: an
// ORDER BY in the CTAS would not order the stored table.
const ReasonCreatedTable = "a created table keeps no order"

// ShowsCreatedRows reports a statement type whose created table's rows
// show in Results.
func ShowsCreatedRows(statementType string) bool { return statementType == "CREATE_TABLE_AS_SELECT" }

// CreatedTable is the table a CTAS job created (nil: none, not a CTAS,
// or one that skipped because the table existed).
func CreatedTable(sum *StatementSummary, job *bigquery.Job) *bq.TableRef {
	if sum == nil || !ShowsCreatedRows(sum.Statement) {
		return nil
	}

	q := queryStats(job)
	if q == nil || q.DdlTargetTable == nil || q.DdlOperationPerformed == "SKIP" {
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
	window := rn.PreviewRows()
	r.pager.setWindow(window, rn.opts.PreviewWindowBytes)

	lister, canList := rn.opts.Metadata.(tableLister)
	opener := rn.opts.PreviewStorage

	switch {
	case canList && previewOverREST(t):
		err = rn.listedRows(ctx, r, fields, t.Schema.Fields, lister, ref, window)
	case opener != nil && (!canList || !rn.storageCoolingDown()):
		err = rn.storageResultWith(ctx, r, fields, opener, ref, window)
		if err != nil && r.Snapshot().Grid == nil && ctx.Err() == nil && canList && rn.noteStorageFailure(err, ref) {
			err = rn.listedRows(ctx, r, fields, t.Schema.Fields, lister, ref, window)
		}
	case canList:
		err = rn.listedRows(ctx, r, fields, t.Schema.Fields, lister, ref, window)
	default:
		r.update(func(s *RunSnapshot) { s.ResultTable = nil })

		return nil
	}

	if err != nil && r.Snapshot().Grid == nil {
		return unreadable(err)
	}

	return err
}

// ctasFirstPage bounds the synchronous first tabledata.list request for
// Load Rows so wide rows never wait for 10,000 rows before showing a grid;
// matching DefaultPreviewRows lets the default initial window finish in one
// request.
const ctasFirstPage = results.DefaultPreviewRows

// listedRows reads a created table over tabledata.list, starting with a
// small first page and paging further windows as the grid scrolls.
func (rn *Runner) listedRows(ctx context.Context, r *Run, fields []results.Field, schema []*bigquery.TableFieldSchema,
	lister tableLister, ref bq.TableRef, window int64,
) error {
	first := min(window, ctasFirstPage)
	if first <= 0 {
		first = ctasFirstPage
	}

	page, err := lister.ListRowsRaw(ctx, ref, "", first)
	if err != nil {
		return err
	}

	r.update(func(s *RunSnapshot) { s.TotalRows = int64(min(page.TotalRows, math.MaxInt64)) })

	next := func(ctx context.Context, token string, maxRows int64) (*bq.RawPage, error) {
		return lister.ListRowsRaw(ctx, ref, token, maxRows)
	}

	return rn.restResult(ctx, r, fields, schema, next, page.Rows, page.PageToken)
}

// maxRowLoads bounds the CTAS jobs a Runner remembers the rows of were
// asked for; the oldest is forgotten first, and its statement shows Load
// Rows again.
const maxRowLoads = 64

// rowLoads remembers, oldest first, the CTAS jobs whose rows Load Rows
// read: picking such a statement again reads them again, as it showed
// them, instead of asking once more. Guarded by Runner.mu.
type rowLoads struct {
	order []string
	set   map[string]bool
}

func rowLoadKey(job bq.JobRef) string { return job.Project + ":" + job.Location + "." + job.JobID }

func (rn *Runner) noteRowLoad(job bq.JobRef) {
	k := rowLoadKey(job)

	rn.mu.Lock()
	defer rn.mu.Unlock()

	if rn.loads.set == nil {
		rn.loads.set = map[string]bool{}
	}

	if rn.loads.set[k] {
		return
	}

	if len(rn.loads.order) >= maxRowLoads {
		delete(rn.loads.set, rn.loads.order[0])
		rn.loads.order = rn.loads.order[1:]
	}

	rn.loads.order = append(rn.loads.order, k)
	rn.loads.set[k] = true
}

func (rn *Runner) rowsLoaded(job bq.JobRef) bool {
	rn.mu.Lock()
	defer rn.mu.Unlock()

	return rn.loads.set[rowLoadKey(job)]
}

// CanLoadRows reports a finished CTAS whose created table's rows are not
// shown yet and can be asked for (Load Rows).
func CanLoadRows(s RunSnapshot) bool {
	return s.State == RunDone && s.Grid == nil && s.Summary != nil && s.Summary.Rows != nil && s.Summary.RowsNote == ""
}

// LoadCreatedRows reads the rows of the table from's CTAS created, in a
// new run that starts as a copy of from's finished one (its job, result,
// statistics and summary) and shows them under the summary. The caller
// shows the new run instead of from. Its job is remembered (maxRowLoads)
// so a later OpenJob of it reads the rows too.
func (rn *Runner) LoadCreatedRows(from *Run) *Run {
	src := from.Snapshot()
	r, ctx := rn.newRun(src.Kind, src.Title)

	r.update(func(s *RunSnapshot) {
		s.SQL, s.Job, s.Result, s.JobDetails = src.SQL, src.Job, src.Result, src.JobDetails
		s.Stages, s.StagesDone, s.SlotMs, s.Summary = src.Stages, src.StagesDone, src.SlotMs, src.Summary
		s.Started = time.Now().Add(-src.Elapsed) // the query's time, plus the read
		s.LoadsRows = true
	})

	go func() {
		defer close(r.done)

		if !CanLoadRows(src) {
			r.finish(ctx, errors.New("app: this statement created no table whose rows can be loaded"))

			return
		}

		if src.Job != nil {
			rn.noteRowLoad(*src.Job)
		}

		r.finish(ctx, rn.createdRows(ctx, r, *src.Summary.Rows))
	}()

	rn.notify(r)

	return r
}
