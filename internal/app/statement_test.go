package app

import (
	"reflect"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

func TestNoResultSet(t *testing.T) {
	noRows := []string{
		"INSERT", "UPDATE", "DELETE", "MERGE", "TRUNCATE_TABLE",
		"CREATE_TABLE", "CREATE_TABLE_AS_SELECT", "CREATE_VIEW", "CREATE_MODEL", "CREATE_MATERIALIZED_VIEW",
		"CREATE_FUNCTION", "CREATE_TABLE_FUNCTION", "CREATE_PROCEDURE", "CREATE_ROW_ACCESS_POLICY",
		"CREATE_SCHEMA", "CREATE_EXTERNAL_SCHEMA", "CREATE_EXTERNAL_TABLE", "CREATE_SNAPSHOT_TABLE",
		"CREATE_SEARCH_INDEX", "CREATE_VECTOR_INDEX", "CREATE_CONNECTION", "CREATE_DATA_POLICY",
		"CREATE_PROPERTY_GRAPH", "CREATE_CAPACITY", "CREATE_RESERVATION", "CREATE_ASSIGNMENT",
		"DROP_TABLE", "DROP_EXTERNAL_TABLE", "DROP_VIEW", "DROP_MODEL", "DROP_MATERIALIZED_VIEW",
		"DROP_FUNCTION", "DROP_TABLE_FUNCTION", "DROP_PROCEDURE", "DROP_SEARCH_INDEX", "DROP_VECTOR_INDEX",
		"DROP_SCHEMA", "DROP_SNAPSHOT_TABLE", "DROP_ROW_ACCESS_POLICY", "DROP_CONNECTION", "DROP_DATA_POLICY",
		"DROP_PROPERTY_GRAPH", "DROP_CAPACITY", "DROP_RESERVATION", "DROP_ASSIGNMENT", "UNDROP_SCHEMA",
		"ALTER_TABLE", "ALTER_VIEW", "ALTER_MATERIALIZED_VIEW", "ALTER_SCHEMA", "ALTER_MODEL",
		"ALTER_SEARCH_INDEX", "ALTER_VECTOR_INDEX", "ALTER_CONNECTION", "ALTER_DATA_POLICY", "ALTER_PROJECT",
		"ALTER_ORGANIZATION", "ALTER_BI_CAPACITY", "ALTER_CAPACITY", "ALTER_RESERVATION",
		"BEGIN_TRANSACTION", "COMMIT_TRANSACTION", "ROLLBACK_TRANSACTION",
		"EXPORT_DATA", "EXPORT_MODEL", "EXPORT_METADATA", "LOAD_DATA",
		"GRANT_ON_SCHEMA", "GRANT_ON_TABLE", "GRANT_ON_VIEW", "GRANT_ON_PROJECT",
		"REVOKE_ON_SCHEMA", "REVOKE_ON_TABLE", "REVOKE_ON_VIEW", "REVOKE_ON_PROJECT", "ASSERT",
	}
	for _, typ := range noRows {
		if !NoResultSet(typ) {
			t.Errorf("NoResultSet(%q) = false, want true", typ)
		}
	}

	for _, typ := range []string{"SELECT", "SCRIPT", "CALL", "", "FUTURE_KIND", "create_table", "CREATE"} {
		if NoResultSet(typ) {
			t.Errorf("NoResultSet(%q) = true, want false", typ)
		}
	}
}

func TestStatementTitle(t *testing.T) {
	for in, want := range map[string]string{
		"CREATE_TABLE_AS_SELECT": "CREATE TABLE AS SELECT",
		"INSERT":                 "INSERT",
		"":                       "",
	} {
		if got := StatementTitle(in); got != want {
			t.Errorf("StatementTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDDLOperationText(t *testing.T) {
	for in, want := range map[string]string{
		"CREATE": "Created", "REPLACE": "Replaced", "DROP": "Dropped",
		"SKIP": "Skipped: nothing changed", "": "", "FUTURE_OP": "FUTURE_OP",
	} {
		if got := DDLOperationText(in); got != want {
			t.Errorf("DDLOperationText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDMLCounts(t *testing.T) {
	stats := &bigquery.DmlStatistics{InsertedRowCount: 1204, UpdatedRowCount: 3}
	cases := []struct {
		typ      string
		stats    *bigquery.DmlStatistics
		affected int64
		want     []DMLCount
	}{
		{"INSERT", stats, 0, []DMLCount{{"inserted", 1204}}},
		{"UPDATE", stats, 0, []DMLCount{{"updated", 3}}},
		{"DELETE", stats, 0, []DMLCount{{"deleted", 0}}},
		{"TRUNCATE_TABLE", &bigquery.DmlStatistics{DeletedRowCount: 9}, 0, []DMLCount{{"deleted", 9}}},
		{"MERGE", stats, 0, []DMLCount{{"inserted", 1204}, {"updated", 3}, {"deleted", 0}}},
		{"INSERT", nil, 7, []DMLCount{{"inserted", 7}}},
		{"MERGE", nil, 7, []DMLCount{{"affected", 7}}},
		{"SELECT", stats, 7, nil},
	}

	for _, c := range cases {
		if got := DMLCounts(c.typ, c.stats, c.affected); !reflect.DeepEqual(got, c.want) {
			t.Errorf("DMLCounts(%s, %+v, %d) = %+v, want %+v", c.typ, c.stats, c.affected, got, c.want)
		}
	}
}

// queryJob is a finished job with the given query statistics.
func queryJob(q *bigquery.JobStatistics2) *bigquery.Job {
	return &bigquery.Job{Statistics: &bigquery.JobStatistics{Query: q}}
}

func tableRef(d, t string) *bigquery.TableReference {
	return &bigquery.TableReference{ProjectId: "p", DatasetId: d, TableId: t}
}

func TestSummarizeStatement(t *testing.T) {
	orders := tableRef("d", "t")
	tableTarget := &StatementTarget{
		Info:    ObjectInfo{Kind: KindTable, Project: "p", Dataset: "d", Name: "t", TableType: "TABLE"},
		Preview: true, Reveal: true,
	}
	ddl := func(typ, op string) *bigquery.JobStatistics2 {
		return &bigquery.JobStatistics2{StatementType: typ, DdlOperationPerformed: op, DdlTargetTable: orders}
	}

	cases := []struct {
		name string
		res  *bq.QueryResult
		q    *bigquery.JobStatistics2
		want StatementSummary
	}{
		{
			"ctas create", &bq.QueryResult{Statement: "CREATE_TABLE_AS_SELECT"}, ddl("CREATE_TABLE_AS_SELECT", "CREATE"),
			StatementSummary{Head: "CREATE TABLE", Line: "Created table", Object: "p.d.t", Target: tableTarget},
		},
		{
			"ctas replace", &bq.QueryResult{Statement: "CREATE_TABLE_AS_SELECT"}, ddl("CREATE_TABLE_AS_SELECT", "REPLACE"),
			StatementSummary{Head: "CREATE TABLE", Line: "Replaced table", Object: "p.d.t", Target: tableTarget},
		},
		{
			"if not exists", nil, ddl("CREATE_TABLE", "SKIP"),
			StatementSummary{Head: "CREATE TABLE", Line: "Table already exists: nothing was created", Object: "p.d.t", Target: tableTarget},
		},
		{
			"drop", nil, ddl("DROP_TABLE", "DROP"),
			StatementSummary{Head: "DROP TABLE", Line: "Dropped table", Object: "p.d.t"},
		},
		{
			"drop if exists", nil, ddl("DROP_TABLE", "SKIP"),
			StatementSummary{Head: "DROP TABLE", Line: "Table did not exist: nothing changed", Object: "p.d.t"},
		},
		{
			"view", nil, ddl("CREATE_VIEW", "CREATE"),
			StatementSummary{
				Head: "CREATE VIEW", Line: "Created view", Object: "p.d.t",
				Target: &StatementTarget{Info: ObjectInfo{Kind: KindView, Project: "p", Dataset: "d", Name: "t", TableType: "VIEW"}, Reveal: true},
			},
		},
		{
			"snapshot", nil, ddl("CREATE_SNAPSHOT_TABLE", "CREATE"),
			StatementSummary{
				Head: "CREATE SNAPSHOT TABLE", Line: "Created snapshot table", Object: "p.d.t",
				Target: &StatementTarget{
					Info:    ObjectInfo{Kind: KindSnapshot, Project: "p", Dataset: "d", Name: "t", TableType: "SNAPSHOT"},
					Preview: true, Reveal: true,
				},
			},
		},
		{
			"function", nil,
			&bigquery.JobStatistics2{
				StatementType: "CREATE_FUNCTION", DdlOperationPerformed: "CREATE",
				DdlTargetRoutine: &bigquery.RoutineReference{ProjectId: "p", DatasetId: "d", RoutineId: "f"},
			},
			StatementSummary{
				Head: "CREATE FUNCTION", Line: "Created function", Object: "p.d.f",
				Target: &StatementTarget{Info: ObjectInfo{Kind: KindRoutine, Project: "p", Dataset: "d", Name: "f"}, Reveal: true},
			},
		},
		{
			"schema", nil,
			&bigquery.JobStatistics2{
				StatementType: "CREATE_SCHEMA", DdlOperationPerformed: "CREATE",
				DdlTargetDataset: &bigquery.DatasetReference{ProjectId: "p", DatasetId: "d"},
			},
			StatementSummary{Head: "CREATE SCHEMA", Line: "Created dataset", Object: "p.d"},
		},
		{
			"rename", nil,
			&bigquery.JobStatistics2{StatementType: "ALTER_TABLE", DdlTargetTable: orders, DdlDestinationTable: tableRef("d", "u")},
			StatementSummary{
				Head: "ALTER TABLE", Line: "Renamed table to", Object: "p.d.u",
				Target: &StatementTarget{
					Info:    ObjectInfo{Kind: KindTable, Project: "p", Dataset: "d", Name: "u", TableType: "TABLE"},
					Preview: true, Reveal: true,
				},
			},
		},
		{
			"alter", nil, ddl("ALTER_TABLE", ""),
			StatementSummary{Head: "ALTER TABLE", Line: "Altered table", Object: "p.d.t", Target: tableTarget},
		},
		{
			"temporary table", nil,
			&bigquery.JobStatistics2{
				StatementType: "CREATE_TABLE_AS_SELECT", DdlOperationPerformed: "CREATE",
				DdlTargetTable: tableRef("_script7f", "tmp"),
			},
			StatementSummary{Head: "CREATE TABLE", Line: "Created temporary table", Object: "tmp"},
		},
		{
			"row access policy", nil,
			&bigquery.JobStatistics2{
				StatementType: "CREATE_ROW_ACCESS_POLICY", DdlOperationPerformed: "CREATE",
				DdlTargetRowAccessPolicy: &bigquery.RowAccessPolicyReference{ProjectId: "p", DatasetId: "d", TableId: "t", PolicyId: "us"},
			},
			StatementSummary{Head: "CREATE ROW ACCESS POLICY", Line: "Created row access policy", Object: "us on p.d.t"},
		},
		{
			"unknown op", nil, ddl("CREATE_TABLE", "FUTURE_OP"),
			StatementSummary{Head: "CREATE TABLE", Line: "Created table", Object: "p.d.t", Target: tableTarget},
		},
		{
			"no job", &bq.QueryResult{Statement: "CREATE_TABLE"}, nil,
			StatementSummary{Head: "CREATE TABLE", Line: "CREATE TABLE completed"},
		},
		{
			"insert", nil,
			&bigquery.JobStatistics2{StatementType: "INSERT", DmlStats: &bigquery.DmlStatistics{InsertedRowCount: 1204}},
			StatementSummary{Head: "1,204 rows inserted", Line: "1,204 rows inserted"},
		},
		{
			"update", nil,
			&bigquery.JobStatistics2{StatementType: "UPDATE", DmlStats: &bigquery.DmlStatistics{UpdatedRowCount: 3}},
			StatementSummary{Head: "3 rows updated", Line: "3 rows updated"},
		},
		{
			"delete", nil,
			&bigquery.JobStatistics2{StatementType: "DELETE", DmlStats: &bigquery.DmlStatistics{DeletedRowCount: 2}},
			StatementSummary{Head: "2 rows deleted", Line: "2 rows deleted"},
		},
		{
			"merge", nil,
			&bigquery.JobStatistics2{StatementType: "MERGE", DmlStats: &bigquery.DmlStatistics{InsertedRowCount: 1204, UpdatedRowCount: 3}},
			StatementSummary{Head: "1,204 rows inserted · 3 updated · 0 deleted", Line: "1,204 rows inserted · 3 updated · 0 deleted"},
		},
		{
			"truncate", nil,
			&bigquery.JobStatistics2{StatementType: "TRUNCATE_TABLE", DmlStats: &bigquery.DmlStatistics{DeletedRowCount: 1234}},
			StatementSummary{Head: "1,234 rows deleted", Line: "1,234 rows deleted"},
		},
		{
			"jobless insert", &bq.QueryResult{Statement: "INSERT", DML: &bigquery.DmlStatistics{InsertedRowCount: 1}}, nil,
			StatementSummary{Head: "1 row inserted", Line: "1 row inserted"},
		},
		{
			"affected only", &bq.QueryResult{Statement: "INSERT", DMLAffected: 5}, nil,
			StatementSummary{Head: "5 rows inserted", Line: "5 rows inserted"},
		},
		{
			"export", nil,
			&bigquery.JobStatistics2{StatementType: "EXPORT_DATA", ExportDataStatistics: &bigquery.ExportDataStatistics{FileCount: 3, RowCount: 1500}},
			StatementSummary{Head: "EXPORT DATA", Line: "Exported 1,500 rows to 3 files"},
		},
		{
			"export no rows", nil,
			&bigquery.JobStatistics2{StatementType: "EXPORT_DATA", ExportDataStatistics: &bigquery.ExportDataStatistics{FileCount: 1}},
			StatementSummary{Head: "EXPORT DATA", Line: "Exported to 1 file"},
		},
		{
			"load", nil,
			&bigquery.JobStatistics2{StatementType: "LOAD_DATA", LoadQueryStatistics: &bigquery.LoadQueryStatistics{OutputRows: 42}},
			StatementSummary{Head: "LOAD DATA", Line: "42 rows loaded"},
		},
		{
			"assert", nil, &bigquery.JobStatistics2{StatementType: "ASSERT"},
			StatementSummary{Head: "ASSERT", Line: "Assertion passed"},
		},
		{
			"grant", nil,
			&bigquery.JobStatistics2{StatementType: "GRANT_ON_TABLE", DclTargetTable: orders},
			StatementSummary{Head: "GRANT ON TABLE", Line: "GRANT ON TABLE completed", Object: "p.d.t"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var job *bigquery.Job
			if c.q != nil {
				job = queryJob(c.q)
			}

			stmt := ""
			if c.res != nil {
				stmt = c.res.Statement
			}

			if stmt == "" {
				stmt = c.q.StatementType
			}

			want := c.want
			want.Statement = stmt

			got, ok := SummarizeStatement(c.res, job)
			if !ok || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v (target %+v), %v\nwant %+v (target %+v)", got, got.Target, ok, want, want.Target)
			}
		})
	}
}

// Statements that may return rows keep the grid, whatever the job says.
func TestSummarizeStatementKeepsRows(t *testing.T) {
	schema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "n", Type: "INTEGER"}}}

	for _, typ := range []string{"SELECT", "SCRIPT", "CALL", "", "FUTURE_KIND"} {
		res := &bq.QueryResult{Statement: typ, Schema: schema}
		job := queryJob(&bigquery.JobStatistics2{StatementType: typ, DdlTargetTable: tableRef("d", "t")})

		if sum, ok := SummarizeStatement(res, job); ok {
			t.Errorf("%q: summary %+v, want none", typ, sum)
		}
	}

	if sum, ok := SummarizeStatement(nil, nil); ok {
		t.Errorf("nil: summary %+v, want none", sum)
	}
}

func TestDDLTargetText(t *testing.T) {
	if got := DDLTargetText(nil); got != "" {
		t.Errorf("nil: %q", got)
	}

	q := &bigquery.JobStatistics2{DdlTargetTable: tableRef("d", "t")}
	if got := DDLTargetText(q); got != "p.d.t" {
		t.Errorf("table: %q", got)
	}
}
