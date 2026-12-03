package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/temptables"
)

// Bounds of FindTempTable.
const (
	// MaxTempChildJobs bounds the child jobs one lookup reads. They come
	// newest first and the newest match wins, so a lookup usually stops
	// on its first page; a loop with more iterations than this may hide
	// an older creation.
	MaxTempChildJobs = 1000
	tempChildPage    = 100
)

// scriptDatasetPrefix starts the dataset that holds a script's temp
// tables: BigQuery names it _script and a hash, and keeps each table's
// declared name (seen on BigQuery, 2026-12-03).
const scriptDatasetPrefix = "_script"

// FindTempTable's failures; TempLookupMessage words them for the user.
var (
	ErrTempNoRun      = errors.New("the query has not run")
	ErrTempNotCreated = errors.New("not created in the last run")
	ErrTempDropped    = errors.New("dropped in the last run")
	ErrTempNoResult   = errors.New("the last run returned no result table")
	ErrTempCap        = errors.New("not found in the child jobs read")
)

// TempRunJob is the job of the open query's last run: the newest of runs
// (FileRuns, newest first) that is not a re-sort.
func TempRunJob(runs []store.Run) (bq.JobRef, error) {
	r, ok := LatestQueryRun(runs)
	if !ok || r.JobID == "" {
		return bq.JobRef{}, ErrTempNoRun
	}

	return bq.JobRef{Project: r.Project, JobID: r.JobID, Location: r.Location}, nil
}

// FindTempTable finds the table behind a Temp Tables row in the run job
// (a script's parent job): a temp table by name, or the result (name "").
//
// A script runs each statement as a child job, listed newest first. A
// temp table is the newest child that created or dropped a table of that
// name in the script's _script… dataset: the DDL target BigQuery reports
// (or, without one, the temp table its statement text names). Names are
// case-sensitive, as BigQuery's are: Stage and stage are two tables. A
// DROP means the table is gone; a permanent table of the same name is not
// it. The result is the newest SELECT statement's destination (an
// anonymous table); a run that is not a script has its own. Child jobs
// evaluating expressions (IF conditions, SET) are skipped.
func FindTempTable(ctx context.Context, be JobsBackend, run bq.JobRef, name string) (bq.TableRef, error) {
	job, err := be.GetJob(ctx, run)
	if err != nil {
		return bq.TableRef{}, err
	}

	notFound := ErrTempNotCreated
	if name == "" {
		notFound = ErrTempNoResult
	}

	if !scriptJob(job) {
		if t := destination(job.Configuration); name == "" && t != nil {
			return *t, nil
		}

		return bq.TableRef{}, notFound
	}

	t, found, err := scanChildren(ctx, be, run, name)
	if err == nil && !found {
		err = notFound
	}

	return t, err
}

// scanChildren reads run's child jobs, newest first, until one decides
// the lookup (found, or an error), they run out (not found) or
// MaxTempChildJobs were read (ErrTempCap).
func scanChildren(ctx context.Context, be JobsBackend, run bq.JobRef, name string) (bq.TableRef, bool, error) {
	token := ""

	for read := 0; read < MaxTempChildJobs; {
		page, err := be.ListJobs(ctx, bq.JobFilter{
			Project: run.Project, ParentJobID: run.JobID, Limit: min(tempChildPage, MaxTempChildJobs-read), PageToken: token,
		})
		if err != nil {
			return bq.TableRef{}, false, err
		}

		for _, c := range page.Jobs {
			if t, done, err := matchChild(c, name); done {
				return t, err == nil, err
			}
		}

		read += len(page.Jobs)
		token = page.NextPageToken

		if token == "" || len(page.Jobs) == 0 {
			return bq.TableRef{}, false, nil
		}
	}

	return bq.TableRef{}, false, ErrTempCap
}

// matchChild decides a lookup at child job c, newest first. It returns
// the table, or done false when c says nothing about name, or the error
// that ends the lookup.
func matchChild(c *bigquery.JobListJobs, name string) (bq.TableRef, bool, error) {
	st := c.Statistics
	if st == nil || st.Query == nil || c.ErrorResult != nil {
		return bq.TableRef{}, false, nil
	}

	if s := st.ScriptStatistics; s != nil && s.EvaluationKind == "EXPRESSION" {
		return bq.TableRef{}, false, nil
	}

	q := st.Query

	if name == "" {
		if q.StatementType != "SELECT" {
			return bq.TableRef{}, false, nil
		}

		if t := destination(c.Configuration); t != nil {
			return *t, true, nil
		}

		return bq.TableRef{}, true, ErrTempNoResult
	}

	if !ddlOnTable(q) || childTarget(c) != name {
		return bq.TableRef{}, false, nil
	}

	switch q.DdlOperationPerformed {
	case "DROP":
		return bq.TableRef{}, true, ErrTempDropped
	case "SKIP": // CREATE … IF NOT EXISTS of a table already there
		return bq.TableRef{}, false, nil
	}

	if t := q.DdlTargetTable; t != nil {
		return bq.TableRef{Project: t.ProjectId, Dataset: t.DatasetId, Table: t.TableId}, true, nil
	}

	if t := destination(c.Configuration); t != nil {
		return *t, true, nil
	}

	return bq.TableRef{}, false, nil
}

// ddlOnTable reports a statement that creates or drops a table.
func ddlOnTable(q *bigquery.JobStatistics2) bool {
	switch q.StatementType {
	case "CREATE_TABLE", "CREATE_TABLE_AS_SELECT", "DROP_TABLE":
		return true
	}

	return false
}

// childTarget is the temp table a child job's statement creates or drops,
// or "" for a permanent table: the DDL target when BigQuery reports one,
// else the name its statement text gives (temptables.Target), so a lookup
// parses no text in the usual case.
func childTarget(c *bigquery.JobListJobs) string {
	if t := c.Statistics.Query.DdlTargetTable; t != nil {
		if strings.HasPrefix(t.DatasetId, scriptDatasetPrefix) {
			return t.TableId
		}

		return ""
	}

	text := ""
	if s := c.Statistics.ScriptStatistics; s != nil && len(s.StackFrames) > 0 && s.StackFrames[0] != nil {
		text = s.StackFrames[0].Text // the leaf frame: this statement
	}

	if text == "" && c.Configuration != nil && c.Configuration.Query != nil {
		text = c.Configuration.Query.Query
	}

	name, _ := temptables.Target(text)

	return name
}

func scriptJob(j *bigquery.Job) bool {
	st := j.Statistics
	if st == nil {
		return false
	}

	return st.NumChildJobs > 0 || st.Query != nil && st.Query.StatementType == "SCRIPT"
}

func destination(c *bigquery.JobConfiguration) *bq.TableRef {
	if c == nil || c.Query == nil || c.Query.DestinationTable == nil {
		return nil
	}

	d := c.Query.DestinationTable

	return &bq.TableRef{Project: d.ProjectId, Dataset: d.DatasetId, Table: d.TableId}
}

// TempLookupMessage words a FindTempTable failure for the status bar;
// name "" is the result.
func TempLookupMessage(name string, err error) string {
	what := name
	if name == "" {
		what = "the result"
	}

	switch {
	case errors.Is(err, ErrTempNoRun):
		return "Run the query first: " + what + " is read from the last run"
	case errors.Is(err, ErrTempNoResult):
		return "The last run returned no result table"
	case name == "":
	case errors.Is(err, ErrTempNotCreated):
		return name + " was not created in the last run"
	case errors.Is(err, ErrTempDropped):
		return name + " was dropped in the last run"
	case errors.Is(err, ErrTempCap):
		return name + " is not among the newest " + strconv.Itoa(MaxTempChildJobs) + " child jobs of the last run"
	}

	return fmt.Sprintf("Could not find %s in the last run: %v", what, err)
}
