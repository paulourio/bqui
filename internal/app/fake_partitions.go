package app

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"

	"github.com/paulourio/bqui/internal/bq"
)

// The fake's partitioned world, for the Partitions tab: events is
// partitioned by day and sessions_hourly by hour. v_joined reads both
// and users; v_authorized reads secret.forbidden, which the caller cannot
// read, so its partitions come from the copy of
// INFORMATION_SCHEMA.PARTITIONS at FakePartitionsCopy (by day, on its
// TIMESTAMP column created_at, which v_authorized has too). Every other
// v_ view reads events.

// FakePartitionsCopy is the fake's copy of INFORMATION_SCHEMA.PARTITIONS.
const FakePartitionsCopy = FakeProject + ".meta.partitions_copy"

// fakeFromTable is the first table a query's FROM names.
var fakeFromTable = regexp.MustCompile("(?i)\\bFROM\\s+`([^`]+)`")

// FakePartitions is how many partitions a fake partitions listing has.
const FakePartitions = 40

// fakePartitionsNewest is the newest fake partition.
var fakePartitionsNewest = time.Date(2026, 12, 10, 23, 0, 0, 0, time.UTC)

// ReferencedTables implements the dry run that names a query's tables:
// the fake's views read the tables above, anything else the tables its
// FROM names (a view's preview query).
func (f *FakeBackend) ReferencedTables(ctx context.Context, req bq.QueryRequest) ([]bq.TableRef, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}

	m := fakeFromTable.FindStringSubmatch(req.SQL)
	if m == nil {
		return nil, nil
	}

	ref := fakeTableRef(m[1])
	if !strings.HasPrefix(ref.Table, "v_") {
		return []bq.TableRef{ref}, nil
	}

	in := func(ds, table string) bq.TableRef {
		return bq.TableRef{Project: ref.Project, Dataset: ds, Table: table}
	}

	switch ref.Table {
	case "v_authorized":
		return []bq.TableRef{{Project: FakeProject, Dataset: "secret", Table: "forbidden"}}, nil
	case "v_joined":
		return []bq.TableRef{in(ref.Dataset, "users"), in(ref.Dataset, "sessions_hourly"), in(ref.Dataset, "events")}, nil
	default:
		return []bq.TableRef{in(ref.Dataset, "events")}, nil
	}
}

// fakePartitionedTable answers GetTable for the tables above that the
// fake's synthetic tables do not cover; ok is false for others.
func fakePartitionedTable(ref bq.TableRef) (*bigquery.Table, bool, error) {
	switch {
	case ref == bq.TableRef{Project: FakeProject, Dataset: "secret", Table: "forbidden"}:
		return nil, true, &googleapi.Error{Code: http.StatusForbidden, Message: "Access Denied: Table " +
			FakeProject + ":secret.forbidden: Permission bigquery.tables.get denied"}
	case ref.String() == FakePartitionsCopy:
		return &bigquery.Table{
			TableReference: restTable(ref), Type: "TABLE", Location: "EU",
			Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
				{Name: "project_id", Type: "STRING"},
				{Name: "dataset_id", Type: "STRING"},
				{Name: "table_id", Type: "STRING"},
				{Name: "partition_column", Type: "STRING"},
				{Name: "partition_type", Type: "STRING"},
				{Name: "cluster_column", Type: "STRING", Mode: "REPEATED"},
				{Name: "partition_id", Type: "STRING"},
				{Name: "records", Type: "INTEGER"},
				{Name: "bytes", Type: "INTEGER"},
				{Name: "updated_at", Type: "TIMESTAMP"},
			}},
			TimePartitioning: &bigquery.TimePartitioning{Type: "DAY", Field: "updated_at"},
			Clustering:       &bigquery.Clustering{Fields: []string{"project_id", "dataset_id", "table_id", "partition_id"}},
		}, true, nil
	}

	return nil, false, nil
}

// withFakePartitioning partitions the synthetic tables events (by day)
// and sessions_hourly (by hour), and gives the v_joined view a column of
// each name.
func withFakePartitioning(t *bigquery.Table) *bigquery.Table {
	switch t.TableReference.TableId {
	case "events":
		t.TimePartitioning = &bigquery.TimePartitioning{Type: "DAY", Field: "created_at"}
	case "sessions_hourly":
		t.TimePartitioning = &bigquery.TimePartitioning{Type: "HOUR", Field: "created_at"}
	case "v_joined", "v_authorized":
		t.Schema.Fields = append(t.Schema.Fields, &bigquery.TableFieldSchema{Name: "created_at", Type: "TIMESTAMP"})
	}

	return t
}

// fakePartitionRows are the rows of a partitions listing (partitionsSQL
// or snapshotPartitionsSQL, whose copy has records and bytes), newest
// first, as BigQuery formats them, or the one row of
// copyPartitionColumnSQL; ok is false for any other query. An hourly
// listing's IDs are hours.
func fakePartitionRows(sql string) (*fakeRows, bool) {
	if strings.HasPrefix(sql, "SELECT `partition_column`, `partition_type`\n") {
		return &fakeRows{
			fields: []*bigquery.TableFieldSchema{
				{Name: "partition_column", Type: "STRING"}, {Name: "partition_type", Type: "STRING"},
			},
			values: [][]any{{"created_at", "TIMESTAMP"}},
		}, true
	}

	if !strings.Contains(sql, "partition_id") || !strings.Contains(sql, "AS `partition`") {
		return nil, false
	}

	hourly := strings.HasPrefix(sql, "SELECT COALESCE(FORMAT_DATETIME")
	snapshot := !strings.Contains(sql, "INFORMATION_SCHEMA.PARTITIONS")

	field := func(name, typ string) *bigquery.TableFieldSchema {
		return &bigquery.TableFieldSchema{Name: name, Type: typ}
	}

	rows := &fakeRows{fields: []*bigquery.TableFieldSchema{
		field("partition", "STRING"), field("total_rows", "INTEGER"), field("total_logical_bytes", "INTEGER"),
		field("total_billable_bytes", "INTEGER"), field("last_modified_time", "TIMESTAMP"), field("storage_tier", "STRING"),
	}}

	if snapshot {
		rows.fields = []*bigquery.TableFieldSchema{
			field("partition", "STRING"), field("records", "INTEGER"), field("bytes", "INTEGER"),
		}
	}

	for i := range FakePartitions {
		at, layout := fakePartitionsNewest.AddDate(0, 0, -i), time.DateOnly
		if hourly {
			at, layout = fakePartitionsNewest.Add(-time.Duration(i)*time.Hour), "2006-01-02 15:00"
		}

		label := at.Format(layout)

		n := 1000 + 37*i
		row := []any{label, strconv.Itoa(n), strconv.Itoa(n * 120)}

		if snapshot {
			rows.values = append(rows.values, row)

			continue
		}

		tier := "ACTIVE"
		if i >= 30 {
			tier = "LONG_TERM"
		}

		rows.values = append(rows.values, append(row, strconv.Itoa(n*120), strconv.FormatInt(at.UnixMicro(), 10), tier))
	}

	return rows, true
}

// partitionsResult answers a partitions listing with its rows, or with
// none and its result table when skipRows; ok is false for any other
// query.
func partitionsResult(res *bq.QueryResult, sql string, skipRows bool) (*bq.QueryResult, bool, error) {
	rows, ok := fakePartitionRows(sql)
	if !ok {
		return nil, false, nil
	}

	raw, err := bq.EncodeRows(rows.tableRows())
	if err != nil {
		return nil, true, fmt.Errorf("fake: partitions: %w", err)
	}

	res.Statement, res.Schema, res.RawRows, res.TotalRows = "SELECT", rows.schema(), raw, uint64(len(rows.values))
	res.Destination = &bq.TableRef{Project: FakeProject, Dataset: FakeStorageDataset, Table: "partitions_result"}

	if skipRows {
		// As BigQuery: the rows stay in the result table.
		res.RawRows, res.RowsSkipped = nil, true
	}

	return res, true, nil
}
