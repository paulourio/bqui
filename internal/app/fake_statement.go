package app

import (
	"regexp"
	"slices"
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Fake statements: DDL and DML answer the way BigQuery does, with the
// statement type, ddlOperationPerformed, the DDL target and dmlStats in
// the job's statistics. A CTAS also gets the created table's schema and
// no rows, the shape that once showed an empty grid. One-part names live
// in the hidden session dataset (temporary tables), two-part names in
// FakeProject. Created tables and views are listed by ListTables until
// dropped; the newest fakeMaxCreated are kept.

// fakeSessionDataset holds one-part names: a session's temporary tables.
const fakeSessionDataset = "_session_fake"

// fakeMaxCreated caps the tables and views the fake remembers creating;
// creating one more forgets the oldest.
const fakeMaxCreated = 64

// fakeStatementOverride makes a SELECT report another statement type
// ("-- fake-statement: FUTURE_KIND"), for unknown-type controls.
var fakeStatementOverride = regexp.MustCompile(`(?m)--\s*fake-statement:\s*(\w+)`)

const fakeName = "(`[^`]+`|[\\w.-]+)"

var (
	fakeCreateTable = regexp.MustCompile(`(?is)^CREATE\s+(OR\s+REPLACE\s+)?(?:TEMP\s+|TEMPORARY\s+)?TABLE\s+(IF\s+NOT\s+EXISTS\s+)?` + fakeName)
	fakeCreateView  = regexp.MustCompile(`(?is)^CREATE\s+(OR\s+REPLACE\s+)?VIEW\s+(IF\s+NOT\s+EXISTS\s+)?` + fakeName)
	fakeCreateDS    = regexp.MustCompile(`(?is)^CREATE\s+SCHEMA\s+(?:IF\s+NOT\s+EXISTS\s+)?` + fakeName)
	fakeDropTable   = regexp.MustCompile(`(?is)^DROP\s+TABLE\s+(IF\s+EXISTS\s+)?` + fakeName)
	fakeAlterTable  = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?` + fakeName)
	fakeAsQuery     = regexp.MustCompile(`(?is)\bAS\s*(\(|SELECT\b|WITH\b)`)
	fakeDDLWords    = regexp.MustCompile(`(?is)^(CREATE|DROP|ALTER)\s+(?:OR\s+REPLACE\s+)?(?:TEMP\s+|TEMPORARY\s+)?(\w+)`)
)

// fakeDML are the counts each fake DML statement reports, by keyword.
var fakeDML = []struct {
	keyword, typ string
	stats        bigquery.DmlStatistics
}{
	{"INSERT", "INSERT", bigquery.DmlStatistics{InsertedRowCount: 1204}},
	{"UPDATE", "UPDATE", bigquery.DmlStatistics{UpdatedRowCount: 3}},
	{"DELETE", "DELETE", bigquery.DmlStatistics{DeletedRowCount: 2}},
	{"MERGE", "MERGE", bigquery.DmlStatistics{InsertedRowCount: 1204, UpdatedRowCount: 3}},
	{"TRUNCATE", "TRUNCATE_TABLE", bigquery.DmlStatistics{DeletedRowCount: 1234}},
}

// fakeStatement is what the fake reports for a statement without rows.
type fakeStatement struct {
	typ     string // API statement type
	op      string // ddlOperationPerformed
	table   *bigquery.TableReference
	dataset *bigquery.DatasetReference
	dml     *bigquery.DmlStatistics
	schema  bool // CTAS: the created table's schema, no rows
}

// fakeCreated is a table or view a fake statement created.
type fakeCreated struct {
	ref bq.TableRef
	typ string // TABLE, VIEW
}

// fakeTableRef resolves a statement's object name (see the package note).
func fakeTableRef(name string) bq.TableRef {
	parts := strings.Split(strings.ReplaceAll(name, "`", ""), ".")

	switch len(parts) {
	case 1:
		return bq.TableRef{Project: FakeProject, Dataset: fakeSessionDataset, Table: parts[0]}
	case 2:
		return bq.TableRef{Project: FakeProject, Dataset: parts[0], Table: parts[1]}
	default:
		return bq.TableRef{Project: parts[0], Dataset: parts[1], Table: strings.Join(parts[2:], ".")}
	}
}

func restTable(r bq.TableRef) *bigquery.TableReference {
	return &bigquery.TableReference{ProjectId: r.Project, DatasetId: r.Dataset, TableId: r.Table}
}

// statement parses sql as a fake DDL or DML statement, applying it to the
// fake's created tables. ok is false for anything else (a query).
func (f *FakeBackend) statement(sql string) (fakeStatement, bool) {
	if m := fakeCreateTable.FindStringSubmatch(sql); m != nil {
		typ := "CREATE_TABLE"
		if fakeAsQuery.MatchString(sql[len(m[0]):]) {
			typ = "CREATE_TABLE_AS_SELECT"
		}

		st := f.create(typ, "TABLE", fakeTableRef(m[3]), m[1] != "", m[2] != "")
		st.schema = typ == "CREATE_TABLE_AS_SELECT"

		if st.schema && st.op != "SKIP" {
			f.noteCTAS(fakeTableRef(m[3]), sql)
		}

		return st, true
	}

	if m := fakeCreateView.FindStringSubmatch(sql); m != nil {
		return f.create("CREATE_VIEW", "VIEW", fakeTableRef(m[3]), m[1] != "", m[2] != ""), true
	}

	if m := fakeCreateDS.FindStringSubmatch(sql); m != nil {
		parts := strings.Split(strings.ReplaceAll(m[1], "`", ""), ".")
		ds := &bigquery.DatasetReference{ProjectId: FakeProject, DatasetId: parts[len(parts)-1]}

		if len(parts) > 1 {
			ds.ProjectId = parts[0]
		}

		return fakeStatement{typ: "CREATE_SCHEMA", op: "CREATE", dataset: ds}, true
	}

	if m := fakeDropTable.FindStringSubmatch(sql); m != nil {
		return f.drop(fakeTableRef(m[2]), m[1] != ""), true
	}

	if m := fakeAlterTable.FindStringSubmatch(sql); m != nil {
		return fakeStatement{typ: "ALTER_TABLE", table: restTable(fakeTableRef(m[1]))}, true
	}

	return fakeOtherStatement(sql)
}

// fakeOtherStatement covers DML and the DDL the fake does not model.
func fakeOtherStatement(sql string) (fakeStatement, bool) {
	upper := strings.ToUpper(sql)

	for _, d := range fakeDML {
		if strings.HasPrefix(upper, d.keyword) {
			stats := d.stats

			return fakeStatement{typ: d.typ, dml: &stats}, true
		}
	}

	if m := fakeDDLWords.FindStringSubmatch(sql); m != nil {
		return fakeStatement{typ: strings.ToUpper(m[1] + "_" + m[2])}, true
	}

	return fakeStatement{}, false
}

// create applies CREATE [OR REPLACE] … [IF NOT EXISTS] ref.
func (f *FakeBackend) create(typ, kind string, ref bq.TableRef, replace, ifNotExists bool) fakeStatement {
	st := fakeStatement{typ: typ, op: "CREATE", table: restTable(ref)}

	exists := f.tableExists(ref)

	switch {
	case exists && ifNotExists:
		st.op = "SKIP"

		return st
	case exists && replace:
		st.op = "REPLACE"
	}

	f.remember(fakeCreated{ref, kind})

	return st
}

// drop applies DROP TABLE [IF EXISTS] ref.
func (f *FakeBackend) drop(ref bq.TableRef, ifExists bool) fakeStatement {
	st := fakeStatement{typ: "DROP_TABLE", op: "DROP", table: restTable(ref)}

	if ifExists && !f.tableExists(ref) {
		st.op = "SKIP"

		return st
	}

	f.mu.Lock()
	f.created = slices.DeleteFunc(f.created, func(c fakeCreated) bool { return c.ref == ref })
	f.mu.Unlock()
	f.dropCTAS(ref)

	return st
}

// tableExists reports whether ref is a fixed fake table or one a fake
// statement created.
func (f *FakeBackend) tableExists(ref bq.TableRef) bool {
	if ref.Project == FakeProject && ref.Dataset != FakeScaleDataset {
		for _, t := range fakeTables(bq.DatasetRef{Project: ref.Project, Dataset: ref.Dataset}) {
			if t.Ref == ref {
				return true
			}
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.ContainsFunc(f.created, func(c fakeCreated) bool { return c.ref == ref })
}

// remember lists c as created (newest last), forgetting the oldest past
// fakeMaxCreated. Hidden datasets are never listed, so are not kept.
func (f *FakeBackend) remember(c fakeCreated) {
	if strings.HasPrefix(c.ref.Dataset, "_") {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.created = slices.DeleteFunc(f.created, func(o fakeCreated) bool { return o.ref == c.ref })
	f.created = append(f.created, c)

	if over := len(f.created) - fakeMaxCreated; over > 0 {
		f.created = slices.Delete(f.created, 0, over)
	}
}

// withCreated appends the tables fake statements created in ds to list.
func (f *FakeBackend) withCreated(ds bq.DatasetRef, list []bq.TableEntry) []bq.TableEntry {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, c := range f.created {
		if c.ref.Project == ds.Project && c.ref.Dataset == ds.Dataset && !slices.ContainsFunc(list, func(e bq.TableEntry) bool { return e.Ref == c.ref }) {
			list = append(list, bq.TableEntry{Ref: c.ref, Type: c.typ})
		}
	}

	return list
}

// apply fills res as BigQuery answers st.
func (st fakeStatement) apply(res *bq.QueryResult) {
	res.Statement = st.typ

	q := res.JobDetails.Statistics.Query
	q.StatementType, q.DdlOperationPerformed = st.typ, st.op
	q.DdlTargetTable, q.DdlTargetDataset = st.table, st.dataset

	if st.dml != nil {
		q.DmlStats = st.dml
		q.NumDmlAffectedRows = st.dml.InsertedRowCount + st.dml.UpdatedRowCount + st.dml.DeletedRowCount
		res.DMLAffected = q.NumDmlAffectedRows
	}

	if st.schema {
		res.Schema, res.TotalRows, res.RawRows = FakeOrdersSchema(), 0, []byte("[]")
	}
}
