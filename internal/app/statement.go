package app

import (
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// noRowsTypes are the statement types outside noRowsPrefixes that never
// return a result set: DML, transaction control, exports, loads and
// assertions.
var noRowsTypes = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "TRUNCATE_TABLE": true,
	"EXPORT_DATA": true, "EXPORT_MODEL": true, "EXPORT_METADATA": true, "LOAD_DATA": true,
	"BEGIN_TRANSACTION": true, "COMMIT_TRANSACTION": true, "ROLLBACK_TRANSACTION": true,
	"ASSERT": true, "UNDROP_SCHEMA": true,
}

// noRowsPrefixes are the statement families that never return a result
// set: DDL and DCL.
var noRowsPrefixes = []string{"CREATE_", "DROP_", "ALTER_", "GRANT_", "REVOKE_"}

// NoResultSet reports whether statementType never returns a result set:
// CREATE_*, DROP_*, ALTER_*, UNDROP_SCHEMA, INSERT, UPDATE, DELETE,
// MERGE, TRUNCATE_TABLE, EXPORT_DATA, EXPORT_MODEL, EXPORT_METADATA,
// LOAD_DATA, GRANT_*, REVOKE_*, BEGIN/COMMIT/ROLLBACK_TRANSACTION and
// ASSERT. SELECT, SCRIPT, CALL, "" and any other type may return rows.
func NoResultSet(statementType string) bool {
	if noRowsTypes[statementType] {
		return true
	}

	for _, p := range noRowsPrefixes {
		if strings.HasPrefix(statementType, p) {
			return true
		}
	}

	return false
}

// StatementTitle is a statement type for people:
// "CREATE_TABLE_AS_SELECT" → "CREATE TABLE AS SELECT".
func StatementTitle(statementType string) string {
	return strings.ReplaceAll(statementType, "_", " ")
}

// StatementSummary is what the Results pane shows for a finished
// statement that returns no rows, instead of a grid.
type StatementSummary struct {
	Statement string // the API type, e.g. CREATE_TABLE_AS_SELECT
	// Head follows "✓ " on the status line: "CREATE TABLE", or a DML
	// statement's counts ("1,204 rows inserted · 3 updated · 0 deleted").
	Head string
	// Line is the pane's sentence: "Created table", "Table already
	// exists: nothing was created", or a DML statement's counts.
	Line string
	// Object names the statement's object after Line ("" none):
	// "my-proj.sales.orders_2026"; a temporary table's bare name.
	Object string
	// Target is what Preview and Show in Explorer act on (nil: neither).
	Target *StatementTarget
	// Rows is the table a CTAS created, whose rows Load Rows reads (nil:
	// none, or the statement skipped because the table existed).
	Rows *bq.TableRef
	// RowsNote says why a CTAS's created table shows no rows after Load
	// Rows ("": it shows them, or they were not asked for).
	RowsNote string
}

// StatementTarget is an object a statement left in place.
type StatementTarget struct {
	Info    ObjectInfo // Kind, Project, Dataset, Name, TableType
	Preview bool       // a native table or snapshot: its rows can be previewed
	Reveal  bool       // listed in the explorer
}

// SummarizeStatement describes res's statement from the job's final
// statistics (job may be nil: a jobless answer). ok is false when the
// statement may return rows (NoResultSet false); the caller then keeps
// the grid path unchanged.
func SummarizeStatement(res *bq.QueryResult, job *bigquery.Job) (StatementSummary, bool) {
	q := queryStats(job)

	stmt := ""
	if res != nil {
		stmt = res.Statement
	}

	if stmt == "" && q != nil {
		stmt = q.StatementType
	}

	if !NoResultSet(stmt) {
		return StatementSummary{}, false
	}

	var sum StatementSummary

	switch {
	case ddlPrefix(stmt) != "":
		sum = summarizeDDL(stmt, q)
	case dmlVerbs[stmt] != nil:
		sum = summarizeDML(stmt, res, q)
	default:
		sum = summarizeOther(stmt, q)
	}

	sum.Statement = stmt

	return sum, true
}

func queryStats(job *bigquery.Job) *bigquery.JobStatistics2 {
	if job == nil || job.Statistics == nil {
		return nil
	}

	return job.Statistics.Query
}

// ddlFamilies are the DDL statement families with the past-tense verb
// used when the job reports no (or an unknown) ddlOperationPerformed.
var ddlFamilies = []struct{ prefix, verb string }{
	{"CREATE_", "Created"}, {"DROP_", "Dropped"}, {"ALTER_", "Altered"}, {"UNDROP_", "Restored"},
}

// ddlPrefix returns stmt's DDL family ("CREATE_", …), or "".
func ddlPrefix(stmt string) string {
	prefix, _ := ddlFamily(stmt)

	return prefix
}

// ddlFamily returns stmt's DDL family and its verb ("", "" when none).
func ddlFamily(stmt string) (prefix, verb string) {
	for _, f := range ddlFamilies {
		if strings.HasPrefix(stmt, f.prefix) {
			return f.prefix, f.verb
		}
	}

	return "", ""
}

// ddlOps are the ddlOperationPerformed values that change the object.
var ddlOps = map[string]string{"CREATE": "Created", "REPLACE": "Replaced", "DROP": "Dropped"}

// DDLOperationText is ddlOperationPerformed for people: CREATE →
// "Created", REPLACE → "Replaced", DROP → "Dropped", SKIP → "Skipped:
// nothing changed", "" → "", anything else unchanged.
func DDLOperationText(op string) string {
	if v, ok := ddlOps[op]; ok {
		return v
	}

	if op == "SKIP" {
		return "Skipped: nothing changed"
	}

	return op
}

// ddlNoun is the object a DDL statement type acts on, for people:
// CREATE_TABLE_AS_SELECT → "table", DROP_SCHEMA → "dataset",
// CREATE_ROW_ACCESS_POLICY → "row access policy".
func ddlNoun(stmt string) string {
	n := strings.TrimSuffix(strings.TrimPrefix(stmt, ddlPrefix(stmt)), "_AS_SELECT")
	n = strings.ToLower(strings.ReplaceAll(n, "_", " "))

	if n == "schema" || n == "external schema" {
		return strings.TrimSuffix(n, "schema") + "dataset"
	}

	return n
}

// ddlTargetKinds maps a DDL noun to the explorer kind of its object and
// the table type the inspector reads; nouns not listed get no buttons.
var ddlTargetKinds = map[string]struct {
	kind      NodeKind
	tableType string
}{
	"table":             {KindTable, "TABLE"},
	"snapshot table":    {KindSnapshot, "SNAPSHOT"},
	"external table":    {KindExternalTable, "EXTERNAL"},
	"view":              {KindView, "VIEW"},
	"materialized view": {KindMaterializedView, "MATERIALIZED_VIEW"},
	"function":          {KindRoutine, ""},
	"table function":    {KindRoutine, ""},
	"procedure":         {KindRoutine, ""},
}

func summarizeDDL(stmt string, q *bigquery.JobStatistics2) StatementSummary {
	head := strings.TrimSuffix(StatementTitle(stmt), " AS SELECT")
	if q == nil {
		return StatementSummary{Head: head, Line: head + " completed"}
	}

	noun := ddlNoun(stmt)
	obj, ok := ddlObjectOf(q, true)

	if ok && obj.hidden {
		noun = "temporary " + noun
	}

	sum := StatementSummary{Head: head, Line: ddlLine(stmt, noun, q), Object: obj.text}

	renamed := q.DdlDestinationTable != nil
	if renamed {
		sum.Line = "Renamed " + noun + " to"
	}

	gone := strings.HasPrefix(stmt, "DROP_") || q.DdlOperationPerformed == "DROP"
	if t, known := ddlTargetKinds[noun]; known && ok && !obj.hidden && !gone {
		info := ObjectInfo{Kind: t.kind, Project: obj.project, Dataset: obj.dataset, Name: obj.name, TableType: t.tableType}
		preview := t.kind == KindTable || t.kind == KindSnapshot
		sum.Target = &StatementTarget{Info: info, Preview: preview, Reveal: true}
	}

	return sum
}

// ddlLine is the sentence before a DDL statement's object: "Created
// table", "Table already exists: nothing was created", …
func ddlLine(stmt, noun string, q *bigquery.JobStatistics2) string {
	op := q.DdlOperationPerformed
	if op == "SKIP" {
		switch {
		case strings.HasPrefix(stmt, "CREATE_"):
			return capitalize(noun) + " already exists: nothing was created"
		case strings.HasPrefix(stmt, "DROP_"):
			return capitalize(noun) + " did not exist: nothing changed"
		default:
			return "Nothing changed"
		}
	}

	verb, ok := ddlOps[op]
	if !ok {
		_, verb = ddlFamily(stmt)
	}

	return verb + " " + noun
}

func capitalize(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

// ddlObject is the object a DDL statement named.
type ddlObject struct {
	project, dataset, name string
	text                   string // for people: "p.d.t", "p.d", a temporary object's bare name
	hidden                 bool   // in a dataset the explorer does not list (session, script)
}

// ddlObjectOf reads the statement's object: the renamed table (when
// renamed is set), else the target table, routine or dataset, else the
// row access policy.
func ddlObjectOf(q *bigquery.JobStatistics2, renamed bool) (ddlObject, bool) {
	var o ddlObject

	switch {
	case renamed && q.DdlDestinationTable != nil:
		t := q.DdlDestinationTable
		o = ddlObject{project: t.ProjectId, dataset: t.DatasetId, name: t.TableId}
	case q.DdlTargetTable != nil:
		t := q.DdlTargetTable
		o = ddlObject{project: t.ProjectId, dataset: t.DatasetId, name: t.TableId}
	case q.DdlTargetRoutine != nil:
		r := q.DdlTargetRoutine
		o = ddlObject{project: r.ProjectId, dataset: r.DatasetId, name: r.RoutineId}
	case q.DdlTargetDataset != nil:
		d := q.DdlTargetDataset

		return ddlObject{project: d.ProjectId, dataset: d.DatasetId, text: d.ProjectId + "." + d.DatasetId}, true
	case q.DdlTargetRowAccessPolicy != nil:
		p := q.DdlTargetRowAccessPolicy
		table := bq.TableRef{Project: p.ProjectId, Dataset: p.DatasetId, Table: p.TableId}

		return ddlObject{text: p.PolicyId + " on " + table.String()}, true
	default:
		return ddlObject{}, false
	}

	o.hidden = strings.HasPrefix(o.dataset, "_")
	o.text = bq.TableRef{Project: o.project, Dataset: o.dataset, Table: o.name}.String()

	if o.hidden {
		o.text = o.name
	}

	return o, true
}

// DDLTargetText names a DDL job's target as the summary does ("" none);
// for a rename, the table before it.
func DDLTargetText(q *bigquery.JobStatistics2) string {
	if q == nil {
		return ""
	}

	o, _ := ddlObjectOf(q, false)

	return o.text
}

// DMLCount is how many rows a DML statement changed one way.
type DMLCount struct {
	Verb string // inserted, updated, deleted, affected
	Rows int64
}

// dmlVerbs lists the counts each DML statement type reports, in order.
var dmlVerbs = map[string][]string{
	"INSERT":         {"inserted"},
	"UPDATE":         {"updated"},
	"DELETE":         {"deleted"},
	"TRUNCATE_TABLE": {"deleted"},
	"MERGE":          {"inserted", "updated", "deleted"},
}

// DMLCounts lists the counts statementType reports: INSERT inserted,
// UPDATE updated, DELETE and TRUNCATE_TABLE deleted, MERGE all three
// (zeros included). With stats nil, affected (numDmlAffectedRows) is
// reported under the statement's own verb, or "affected" for a MERGE.
// Not a DML type: nil.
func DMLCounts(statementType string, stats *bigquery.DmlStatistics, affected int64) []DMLCount {
	verbs := dmlVerbs[statementType]
	if verbs == nil {
		return nil
	}

	if stats == nil {
		verb := verbs[0]
		if len(verbs) > 1 {
			verb = "affected"
		}

		return []DMLCount{{verb, affected}}
	}

	byVerb := map[string]int64{
		"inserted": stats.InsertedRowCount, "updated": stats.UpdatedRowCount, "deleted": stats.DeletedRowCount,
	}
	out := make([]DMLCount, len(verbs))

	for i, v := range verbs {
		out[i] = DMLCount{v, byVerb[v]}
	}

	return out
}

// DMLCountsText joins counts for people: "1,204 rows inserted · 3
// updated · 0 deleted" (only the first names rows).
func DMLCountsText(counts []DMLCount) string {
	parts := make([]string, len(counts))

	for i, c := range counts {
		parts[i] = CountInt(c.Rows) + " " + c.Verb
		if i == 0 {
			parts[i] = rowsOf(c.Rows) + " " + c.Verb
		}
	}

	return strings.Join(parts, " · ")
}

// rowsOf is "1 row", "1,204 rows".
func rowsOf(n int64) string {
	if n == 1 {
		return "1 row"
	}

	return CountInt(n) + " rows"
}

func summarizeDML(stmt string, res *bq.QueryResult, q *bigquery.JobStatistics2) StatementSummary {
	var (
		stats    *bigquery.DmlStatistics
		affected int64
	)

	if res != nil {
		stats, affected = res.DML, res.DMLAffected
	}

	if q != nil {
		if q.DmlStats != nil {
			stats = q.DmlStats
		}

		if affected == 0 {
			affected = q.NumDmlAffectedRows
		}
	}

	text := DMLCountsText(DMLCounts(stmt, stats, affected))

	return StatementSummary{Head: text, Line: text}
}

// otherLines are the sentences of statements with fixed outcomes.
var otherLines = map[string]string{
	"ASSERT":               "Assertion passed",
	"BEGIN_TRANSACTION":    "Transaction started",
	"COMMIT_TRANSACTION":   "Transaction committed",
	"ROLLBACK_TRANSACTION": "Transaction rolled back",
}

func summarizeOther(stmt string, q *bigquery.JobStatistics2) StatementSummary {
	title := StatementTitle(stmt)
	sum := StatementSummary{Head: title, Line: title + " completed"}

	if line, ok := otherLines[stmt]; ok {
		sum.Line = line
	}

	if q == nil {
		return sum
	}

	switch {
	case stmt == "EXPORT_DATA" && q.ExportDataStatistics != nil:
		e := q.ExportDataStatistics

		sum.Line = "Exported to " + countOf(e.FileCount, "file", "files")
		if e.RowCount > 0 {
			sum.Line = "Exported " + rowsOf(e.RowCount) + " to " + countOf(e.FileCount, "file", "files")
		}
	case stmt == "LOAD_DATA" && q.LoadQueryStatistics != nil:
		sum.Line = rowsOf(q.LoadQueryStatistics.OutputRows) + " loaded"
	default:
		sum.Object = dclTargetText(q)
	}

	return sum
}

// countOf is "1 file", "1,204 files".
func countOf(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}

	return CountInt(n) + " " + many
}

// dclTargetText names a GRANT or REVOKE statement's object ("" none).
func dclTargetText(q *bigquery.JobStatistics2) string {
	switch {
	case q.DclTargetTable != nil:
		t := q.DclTargetTable

		return bq.TableRef{Project: t.ProjectId, Dataset: t.DatasetId, Table: t.TableId}.String()
	case q.DclTargetView != nil:
		t := q.DclTargetView

		return bq.TableRef{Project: t.ProjectId, Dataset: t.DatasetId, Table: t.TableId}.String()
	case q.DclTargetDataset != nil:
		return q.DclTargetDataset.ProjectId + "." + q.DclTargetDataset.DatasetId
	default:
		return ""
	}
}
