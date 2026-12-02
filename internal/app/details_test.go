package app

import (
	"context"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

var testFmt = Formatter{Loc: time.FixedZone("BRT", -3*3600)}

func fakeTable(t *testing.T, ref string) *bigquery.Table {
	t.Helper()

	r, err := bq.ParseTableRef(ref, "")
	if err != nil {
		t.Fatal(err)
	}

	tbl, err := (&FakeBackend{}).GetTable(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}

	return tbl
}

func section(ss []Section, title string) map[string]string {
	for _, s := range ss {
		if s.Title == title {
			m := make(map[string]string)
			for _, r := range s.Rows {
				m[r.Key] = r.Value
			}

			return m
		}
	}

	return nil
}

func TestTableSectionsPartitionedClustered(t *testing.T) {
	ss := testFmt.TableSections(fakeTable(t, "bigquery-public-data.wikipedia.pageviews_2024"))

	info := section(ss, "Table info")
	if info["Table ID"] != "bigquery-public-data.wikipedia.pageviews_2024" || !strings.HasSuffix(info["Created"], "UTC-3") {
		t.Errorf("info = %v", info)
	}

	part := section(ss, "Partitioning and clustering")
	if part["Partitioned by"] != "DAY" || part["Partitioned on field"] != "datehour" || part["Partition filter"] != "Required" || part["Clustered by"] == "" {
		t.Errorf("partitioning = %v", part)
	}

	storage := section(ss, "Storage info")
	if storage["Number of rows"] == "" || !strings.Contains(storage["Total logical bytes"], "iB") {
		t.Errorf("storage = %v", storage)
	}
}

func TestTableSectionsViewSQLAsWritten(t *testing.T) {
	tbl := fakeTable(t, FakeProject+".analytics.v_active_users")
	ss := testFmt.TableSections(tbl)

	r := detailRow(t, ss, "Query", "View query")
	if r.Value != tbl.View.Query || !strings.Contains(r.Value, "max(event_ts)") {
		t.Fatalf("view query not as written: %q", r.Value)
	}

	if r.Body == nil || r.Body.Text != tbl.View.Query || r.Body.Owner != FakeProject+".analytics.v_active_users" || r.Body.Expr {
		t.Errorf("view body = %+v", r.Body)
	}

	if section(ss, "Storage info") != nil {
		t.Error("views have no storage section")
	}

	// Public views hide their SQL from other accounts.
	hidden := detailRow(t, testFmt.TableSections(fakeTable(t, "bigquery-public-data.crypto_bitcoin.transactions")), "Query", "View query")
	if !strings.HasPrefix(hidden.Value, "Not visible") || hidden.Body != nil {
		t.Errorf("hidden view query = %+v", hidden)
	}
}

func TestTableSectionsExternal(t *testing.T) {
	ss := testFmt.TableSections(fakeTable(t, "bigquery-public-data.ml_datasets.holidays_and_events_for_forecasting"))

	ext := section(ss, "External data")
	if ext == nil || ext["Source format"] == "" || !strings.HasPrefix(ext["Source URIs"], "gs://") {
		t.Fatalf("external = %v", ext)
	}
}

func TestSchemaTreeNestedAndBadges(t *testing.T) {
	ga := fakeTable(t, "bigquery-public-data.google_analytics_sample.ga_sessions_20170801")
	tree := SchemaTree(ga)

	var hits *SchemaField

	for i := range tree {
		if tree[i].Name == "hits" {
			hits = &tree[i]
		}
	}

	if hits == nil || hits.Type != "RECORD" || hits.Mode != "REPEATED" || len(hits.Children) < 10 {
		t.Fatalf("hits = %+v", hits)
	}

	if n := CountFields(tree); n < 200 {
		t.Errorf("ga_sessions field count = %d", n)
	}

	wiki := SchemaTree(fakeTable(t, "bigquery-public-data.wikipedia.pageviews_2024"))

	var attrs []string
	for _, f := range wiki {
		attrs = append(attrs, f.Name+"="+f.Attr())
	}

	joined := strings.Join(attrs, " ")
	if !strings.Contains(joined, "datehour=R+P") && !strings.Contains(joined, "datehour=P") || !strings.Contains(joined, "C1") {
		t.Errorf("attrs = %s", joined)
	}
}

func TestSchemaAttrCodes(t *testing.T) {
	tbl := &bigquery.Table{
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "order_id", Type: "INTEGER", Mode: "REQUIRED"},
			{Name: "line", Type: "INTEGER", Mode: "REQUIRED"},
			{Name: "customer_id", Type: "INTEGER"},
			{Name: "created_at", Type: "TIMESTAMP", Mode: "REQUIRED"},
			{Name: "email", Type: "STRING", PolicyTags: &bigquery.TableFieldSchemaPolicyTags{Names: []string{"pii"}}},
			{Name: "items", Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{{Name: "order_id", Type: "INTEGER"}}},
		}},
		TimePartitioning: &bigquery.TimePartitioning{Field: "created_at", Type: "DAY"},
		Clustering:       &bigquery.Clustering{Fields: []string{"created_at", "customer_id"}},
		TableConstraints: &bigquery.TableConstraints{
			PrimaryKey: &bigquery.TableConstraintsPrimaryKey{Columns: []string{"order_id", "line"}},
			ForeignKeys: []*bigquery.TableConstraintsForeignKeys{{
				Name:             "fk_customer",
				ReferencedTable:  &bigquery.TableConstraintsForeignKeysReferencedTable{ProjectId: "p", DatasetId: "d", TableId: "customers"},
				ColumnReferences: []*bigquery.TableConstraintsForeignKeysColumnReferences{{ReferencingColumn: "customer_id", ReferencedColumn: "id"}},
			}},
		},
	}

	tree := SchemaTree(tbl)
	want := map[string]string{
		"order_id": "R+PK", "line": "R+PK", "customer_id": "FK+C2", "created_at": "R+P+C1", "email": "T", "items": "A",
	}

	for _, f := range tree {
		if got := f.Attr(); got != want[f.Name] {
			t.Errorf("%s attr = %q, want %q", f.Name, got, want[f.Name])
		}
	}

	// Constraints name top-level columns: a nested field of the same name is not a key.
	if nested := tree[5].Children[0]; nested.Attr() != "" {
		t.Errorf("nested order_id attr = %q", nested.Attr())
	}

	details := map[string]string{
		"line":        "R: REQUIRED\nPK: primary key (column 2 of 2)",
		"customer_id": "FK: foreign key fk_customer → p.d.customers.id\nC2: clustering column 2 of 2",
		"created_at":  "R: REQUIRED\nP: partitioning column (DAY)\nC1: clustering column 1 of 2",
		"email":       "T: policy tags pii",
		"items":       "A: REPEATED, an array of values",
	}

	for _, f := range tree {
		if want, ok := details[f.Name]; ok && f.AttrDetail() != want {
			t.Errorf("%s detail = %q, want %q", f.Name, f.AttrDetail(), want)
		}
	}
}

func TestFieldTypeParameterized(t *testing.T) {
	tests := map[string]*bigquery.TableFieldSchema{
		"STRING(10)":       {Type: "STRING", MaxLength: 10},
		"NUMERIC(10, 2)":   {Type: "NUMERIC", Precision: 10, Scale: 2},
		"BIGNUMERIC(40)":   {Type: "BIGNUMERIC", Precision: 40},
		"RANGE<DATE>":      {Type: "RANGE", RangeElementType: &bigquery.TableFieldSchemaRangeElementType{Type: "DATE"}},
		"TIMESTAMP":        {Type: "TIMESTAMP"},
		"BYTES":            {Type: "BYTES"},
		"GEOGRAPHY":        {Type: "GEOGRAPHY"},
		"RECORD":           {Type: "RECORD"},
		"JSON":             {Type: "JSON"},
		"STRING":           {Type: "STRING"},
		"NUMERIC":          {Type: "NUMERIC"},
		"INTERVAL":         {Type: "INTERVAL"},
		"BIGNUMERIC":       {Type: "BIGNUMERIC"},
		"INTEGER":          {Type: "INTEGER"},
		"FLOAT":            {Type: "FLOAT"},
		"BOOLEAN":          {Type: "BOOLEAN"},
		"DATETIME":         {Type: "DATETIME"},
		"TIME":             {Type: "TIME"},
		"DATE":             {Type: "DATE"},
		"RANGE":            {Type: "RANGE"},
		"BYTES(16)":        {Type: "BYTES", MaxLength: 16},
		"NUMERIC(38, 9)":   {Type: "NUMERIC", Precision: 38, Scale: 9},
		"BIGNUMERIC(1, 1)": {Type: "BIGNUMERIC", Precision: 1, Scale: 1},
	}

	for want, f := range tests {
		if got := FieldType(f); got != want {
			t.Errorf("FieldType(%+v) = %q, want %q", f, got, want)
		}
	}
}

func TestDatasetRoutineModelSections(t *testing.T) {
	be := &FakeBackend{}
	ctx := context.Background()

	d, err := be.GetDataset(ctx, bq.DatasetRef{Project: "bigquery-public-data", Dataset: "samples"})
	if err != nil {
		t.Fatal(err)
	}

	if section(testFmt.DatasetSections(d), "Dataset info")["Dataset ID"] != "bigquery-public-data.samples" {
		t.Error("dataset id missing")
	}

	r, err := be.GetRoutine(ctx, bq.ObjectRef{Project: "bigquery-public-data", Dataset: "persistent_udfs", Table: "bignumber_add"})
	if err != nil {
		t.Fatal(err)
	}

	rs := testFmt.RoutineSections(r)
	if section(rs, "Definition")["Body"] == "" || section(rs, "Signature")["Returns"] == "" {
		t.Errorf("routine sections = %+v", rs)
	}

	m, err := be.GetModel(ctx, bq.ObjectRef{Project: "bigquery-public-data", Dataset: "ml_datasets", Table: "bqml_kmeans_model"})
	if err != nil {
		t.Fatal(err)
	}

	if section(testFmt.ModelSections(m), "Model info")["Model type"] != "KMEANS" {
		t.Error("model type missing")
	}
}

func TestModelSchema(t *testing.T) {
	m, err := (&FakeBackend{}).GetModel(context.Background(),
		bq.ObjectRef{Project: "bigquery-public-data", Dataset: "ml_datasets", Table: "bqml_kmeans_model"})
	if err != nil {
		t.Fatal(err)
	}

	// A k-means model has inputs only: one group, no empty Labels group.
	tree := ModelSchema(m)
	if len(tree) != 1 || !tree[0].Group || tree[0].Name != "Input features (13)" || len(tree[0].Children) != 13 {
		t.Fatalf("kmeans schema = %+v", tree)
	}

	if age := tree[0].Children[0]; age.Name != "age" || age.Type != "INT64" || age.Mode != "NULLABLE" || age.Group || age.Attr() != "" {
		t.Errorf("first feature = %+v", age)
	}

	// The columns live in the Schema tab only, not repeated in Details.
	for _, s := range testFmt.ModelSections(m) {
		if s.Title != "Model info" && s.Title != "Training" {
			t.Errorf("unexpected details section %q", s.Title)
		}
	}

	kind := func(k string) *bigquery.StandardSqlDataType { return &bigquery.StandardSqlDataType{TypeKind: k} }
	tree = ModelSchema(&bigquery.Model{
		FeatureColumns: []*bigquery.StandardSqlField{
			nil,
			{Name: "age", Type: kind("INT64")},
			{Name: "visits", Type: &bigquery.StandardSqlDataType{TypeKind: "ARRAY", ArrayElementType: &bigquery.StandardSqlDataType{
				TypeKind: "STRUCT", StructType: &bigquery.StandardSqlStructType{Fields: []*bigquery.StandardSqlField{
					{Name: "page", Type: kind("STRING")}, {Name: "secs", Type: kind("FLOAT64")},
				}},
			}}},
		},
		LabelColumns: []*bigquery.StandardSqlField{{Name: "predicted_churned", Type: kind("BOOL")}},
		TransformColumns: []*bigquery.TransformColumn{
			nil,
			{Name: "age_bucket", Type: kind("STRING"), TransformSql: " ML.BUCKETIZE(age, [18, 30, 50]) "},
		},
	})

	var names []string
	for _, g := range tree {
		names = append(names, g.Name)
	}

	if strings.Join(names, "|") != "Input features (2)|Labels (1)|Transform outputs (1)" {
		t.Fatalf("groups = %q", names)
	}

	visits := tree[0].Children[1]
	if visits.Type != "STRUCT" || visits.Mode != "REPEATED" || visits.Attr() != "A" || len(visits.Children) != 2 ||
		visits.Children[1].Name != "secs" || visits.Children[1].Type != "FLOAT64" {
		t.Errorf("ARRAY<STRUCT> feature = %+v", visits)
	}

	if tr := tree[2].Children[0]; tr.Type != "STRING" || tr.Description != "ML.BUCKETIZE(age, [18, 30, 50])" {
		t.Errorf("transform column = %+v", tr)
	}

	if CountFields(tree) != 3+2+2+2 {
		t.Errorf("CountFields = %d, want 9 (3 groups, 6 fields)", CountFields(tree))
	}

	if ModelSchema(nil) != nil || ModelSchema(&bigquery.Model{}) != nil {
		t.Error("ModelSchema of nil or column-less model should be nil")
	}
}

func TestFormattingHelpers(t *testing.T) {
	cases := map[string]string{
		Count(0):                      "0",
		Count(999):                    "999",
		Count(164656):                 "164,656",
		Count(1234567890):             "1,234,567,890",
		Bytes(512):                    "512 B",
		Bytes(6_430_000):              "6.13 MiB",
		Duration(60 * 86_400_000):     "60 days",
		Duration(3_600_000):           "1 hour",
		Duration(0):                   "",
		utcOffset(0):                  "UTC",
		utcOffset(-3 * 3600):          "UTC-3",
		utcOffset(5*3600 + 30*60):     "UTC+5:30",
		testFmt.Millis(0):             "",
		testFmt.Millis(1700000000000): "Nov 14, 2023, 7:13:20 PM UTC-3",
	}

	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestFormatterAndSchemaTreeNilInputs(t *testing.T) {
	if got := testFmt.TableSections(nil); got != nil {
		t.Errorf("TableSections(nil) = %+v, want nil", got)
	}

	if got := testFmt.DatasetSections(nil); got != nil {
		t.Errorf("DatasetSections(nil) = %+v, want nil", got)
	}

	if got := testFmt.RoutineSections(nil); got != nil {
		t.Errorf("RoutineSections(nil) = %+v, want nil", got)
	}

	if got := testFmt.ModelSections(nil); got != nil {
		t.Errorf("ModelSections(nil) = %+v, want nil", got)
	}

	if got := SchemaTree(nil); got != nil {
		t.Errorf("SchemaTree(nil) = %+v, want nil", got)
	}

	if got := FieldType(nil); got != "" {
		t.Errorf("FieldType(nil) = %q, want empty", got)
	}

	tree := SchemaTree(&bigquery.Table{
		Schema: &bigquery.TableSchema{
			Fields: []*bigquery.TableFieldSchema{
				nil,
				{
					Name:   "parent",
					Type:   "RECORD",
					Fields: []*bigquery.TableFieldSchema{nil, {Name: "child", Type: "STRING"}},
				},
			},
		},
	})
	if len(tree) != 1 || tree[0].Name != "parent" || len(tree[0].Children) != 1 || tree[0].Children[0].Name != "child" {
		t.Errorf("SchemaTree with nil elements = %+v", tree)
	}
}

// detailRow returns the row key of section title, or fails.
func detailRow(t *testing.T, ss []Section, title, key string) Detail {
	t.Helper()

	for _, s := range ss {
		if s.Title != title {
			continue
		}

		for _, r := range s.Rows {
			if r.Key == key {
				return r
			}
		}
	}

	t.Fatalf("no %s/%s row in %+v", title, key, ss)

	return Detail{}
}

func fakeRoutine(t *testing.T, ref string) *bigquery.Routine {
	t.Helper()

	r, err := bq.ParseTableRef(ref, "")
	if err != nil {
		t.Fatal(err)
	}

	rt, err := (&FakeBackend{}).GetRoutine(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}

	return rt
}

// checkHighlighted fails unless r's spans cover its value with a keyword.
func checkHighlighted(t *testing.T, r Detail) {
	t.Helper()

	if joinSpans(r.SQL) != r.Value {
		t.Fatalf("%s: spans do not cover the value", r.Key)
	}

	for _, s := range r.SQL {
		if s.Kind == SQLKeyword {
			return
		}
	}

	t.Errorf("%s: no keyword span in %+v", r.Key, r.SQL)
}

func TestSQLDetailsHighlighted(t *testing.T) {
	view := testFmt.TableSections(fakeTable(t, FakeProject+".analytics.v_active_users"))
	checkHighlighted(t, detailRow(t, view, "Query", "View query"))

	mv := &bigquery.Table{
		TableReference:   &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "mv"},
		Type:             "MATERIALIZED_VIEW",
		MaterializedView: &bigquery.MaterializedViewDefinition{Query: "select day, count(*) as n from `p.d.events` group by day"},
	}
	checkHighlighted(t, detailRow(t, testFmt.TableSections(mv), "Materialized view", "Query"))

	sqlFn := testFmt.RoutineSections(fakeRoutine(t, "bigquery-public-data.persistent_udfs.azimuth_to_geog_point"))
	checkHighlighted(t, detailRow(t, sqlFn, "Definition", "Body"))

	// Control: a JavaScript body is not SQL.
	js := testFmt.RoutineSections(fakeRoutine(t, "bigquery-public-data.persistent_udfs.bignumber_add"))
	if r := detailRow(t, js, "Definition", "Body"); len(r.SQL) != 0 || !r.Mono {
		t.Errorf("JavaScript body: %d spans, mono %v", len(r.SQL), r.Mono)
	}

	// Control: a hidden view's text is prose.
	hidden := testFmt.TableSections(fakeTable(t, "bigquery-public-data.crypto_bitcoin.transactions"))
	if r := detailRow(t, hidden, "Query", "View query"); len(r.SQL) != 0 {
		t.Errorf("hidden view: %d spans", len(r.SQL))
	}
}

func TestSQLDetailsHighlightBound(t *testing.T) {
	routine := func(body string) Detail {
		r := &bigquery.Routine{
			RoutineReference: &bigquery.RoutineReference{ProjectId: "p", DatasetId: "d", RoutineId: "f"},
			RoutineType:      "PROCEDURE",
			DefinitionBody:   body,
		}

		d := detailRow(t, testFmt.RoutineSections(r), "Definition", "Body")
		if len(d.SQL) == 0 {
			t.Fatal("body not highlighted")
		}

		return d
	}

	// A body ending in "select": over the cap the shown text is cut
	// there and the note past the highlighting cap is one plain span; at
	// exactly the cap the keyword is highlighted (control).
	body := func(n int) string { return "1" + strings.Repeat(" ", n-1) + "select" }

	r := routine(body(MaxHighlightBytes - 5))
	if last := r.SQL[len(r.SQL)-1]; joinSpans(r.SQL) != r.Value || last.Kind != SQLPlain || !strings.HasPrefix(last.Text, "\n-- … 1 B more") {
		t.Errorf("over the cap: last span %+v", last)
	}

	r = routine(body(MaxHighlightBytes - 6))
	if last := r.SQL[len(r.SQL)-1]; len(r.Value) != MaxHighlightBytes || last.Kind != SQLKeyword || last.Text != "select" {
		t.Errorf("at the cap: last span %+v", last)
	}

	checkHighlighted(t, r)
}
