package app

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Fake scripts: SQL with several statements, split at a semicolon that
// ends a line, records one child job per statement, as BigQuery runs a
// script (no nested blocks: FOR or BEGIN bodies split too). A CREATE TEMP
// TABLE child names its table in the script's dataset (_script<job>), a
// SELECT child its anonymous result table there; ListJobs lists them only
// for their parent's ParentJobID. The parent's own result is unchanged.

// fakeMaxScriptStatements caps the child jobs of one fake script.
const fakeMaxScriptStatements = 200

var fakeStatementEnd = regexp.MustCompile(`;[ \t]*(\r?\n|$)`)

// fakeScriptStatements splits sql into statements; one statement is not
// a script (nil).
func fakeScriptStatements(sql string) []string {
	var out []string

	for _, s := range fakeStatementEnd.Split(sql, fakeMaxScriptStatements+1) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}

	if len(out) < 2 {
		return nil
	}

	return out[:min(len(out), fakeMaxScriptStatements)]
}

// fakeChildJobs are the child jobs of a fake script run as parent.
func fakeChildJobs(parent bq.JobRef, stmts []string, started time.Time) []*bigquery.Job {
	ds := "_script" + parent.JobID
	out := make([]*bigquery.Job, 0, len(stmts))

	for i, sql := range stmts {
		at := started.Add(time.Duration(i) * time.Millisecond).UnixMilli()
		q := &bigquery.JobStatistics2{StatementType: "OTHER"}
		conf := &bigquery.JobConfigurationQuery{Query: sql, Priority: "INTERACTIVE"}

		switch upper := strings.ToUpper(sql); {
		case fakeCreateTable.MatchString(sql):
			m := fakeCreateTable.FindStringSubmatch(sql)
			q.StatementType, q.DdlOperationPerformed = "CREATE_TABLE", "CREATE"

			if fakeAsQuery.MatchString(sql[len(m[0]):]) {
				q.StatementType = "CREATE_TABLE_AS_SELECT"
			}

			if m[1] != "" {
				q.DdlOperationPerformed = "REPLACE"
			}

			q.DdlTargetTable = fakeDDLTarget(ds, m[3])
		case fakeDropTable.MatchString(sql):
			m := fakeDropTable.FindStringSubmatch(sql)
			q.StatementType, q.DdlOperationPerformed = "DROP_TABLE", "DROP"
			q.DdlTargetTable = fakeDDLTarget(ds, m[2])
		case strings.HasPrefix(upper, "SELECT"), strings.HasPrefix(upper, "WITH"), strings.HasPrefix(upper, "FROM"):
			q.StatementType = "SELECT"
			conf.DestinationTable = &bigquery.TableReference{ProjectId: FakeProject, DatasetId: ds, TableId: fmt.Sprintf("anon%d", i)}
		}

		out = append(out, &bigquery.Job{
			JobReference:  &bigquery.JobReference{ProjectId: parent.Project, JobId: fmt.Sprintf("script_job_%s_%d", parent.JobID, i), Location: parent.Location},
			UserEmail:     fakeUser,
			Configuration: &bigquery.JobConfiguration{JobType: "QUERY", Query: conf},
			Status:        &bigquery.JobStatus{State: "DONE"},
			Statistics: &bigquery.JobStatistics{
				CreationTime: at, StartTime: at, EndTime: at, ParentJobId: parent.JobID, Query: q,
				ScriptStatistics: &bigquery.ScriptStatistics{
					EvaluationKind: "STATEMENT",
					StackFrames:    []*bigquery.ScriptStackFrame{{StartLine: 1, StartColumn: 1, Text: sql}},
				},
			},
		})
	}

	return out
}

// fakeDDLTarget is the table a script's DDL statement names, as BigQuery
// reports it: a name without a dataset is a temp table in the script's
// dataset ds, a qualified one is that permanent table.
func fakeDDLTarget(ds, name string) *bigquery.TableReference {
	parts := strings.Split(strings.ReplaceAll(name, "`", ""), ".")
	t := &bigquery.TableReference{ProjectId: FakeProject, DatasetId: ds, TableId: parts[len(parts)-1]}

	switch len(parts) {
	case 2:
		t.DatasetId = parts[0]
	case 3:
		t.ProjectId, t.DatasetId = parts[0], parts[1]
	}

	return t
}

// childOf reports whether j is listed for filter: child jobs only for
// their parent's ParentJobID, other jobs only without one.
func childOf(j *bigquery.Job, filter bq.JobFilter) bool {
	parent := ""
	if j.Statistics != nil {
		parent = j.Statistics.ParentJobId
	}

	return parent == filter.ParentJobID
}
