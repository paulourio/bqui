package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// capturingBackend is the fake, keeping the requests of the queries it
// runs.
type capturingBackend struct {
	*FakeBackend

	mu   sync.Mutex
	reqs []bq.QueryRequest
}

func (c *capturingBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	c.mu.Lock()
	c.reqs = append(c.reqs, req)
	c.mu.Unlock()

	return c.FakeBackend.Query(ctx, req)
}

func (c *capturingBackend) last(t *testing.T) bq.QueryRequest {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.reqs) == 0 {
		t.Fatal("no query ran")
	}

	return c.reqs[len(c.reqs)-1]
}

func newPartitionsRunner(t *testing.T) (*Runner, *capturingBackend) {
	t.Helper()

	fake := &FakeBackend{}
	be := &capturingBackend{FakeBackend: fake}

	return NewRunner(RunnerOptions{
		Backend: be, Metadata: fake, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	}), be
}

func fakeRef(table string) bq.TableRef {
	return bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: table}
}

func TestPartitionTargets(t *testing.T) {
	t.Parallel()

	rn, _ := newPartitionsRunner(t)
	base := bq.QueryRequest{Project: FakeProject, Location: "US"}
	ctx := context.Background()

	cases := []struct {
		table string
		want  []PartitionTarget
		err   error
	}{
		{table: "events", want: []PartitionTarget{
			{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", Readable: true},
		}},
		{table: "users", err: ErrNotPartitioned},
		// A view lists the base table the dry run names.
		{table: "v_active_users", want: []PartitionTarget{
			{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", Readable: true},
		}},
		// users is not partitioned; both others are, and the view has
		// their column, so the dry run's order stands.
		{table: "v_joined", want: []PartitionTarget{
			{Table: fakeRef("sessions_hourly"), Unit: UnitHour, Column: "created_at", Readable: true, Exposed: true},
			{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", Readable: true, Exposed: true},
		}},
		// An authorized view's base table cannot be read: kept, unit unknown.
		{table: "v_authorized", want: []PartitionTarget{
			{Table: bq.TableRef{Project: FakeProject, Dataset: "secret", Table: "forbidden"}},
		}},
	}

	for _, tc := range cases {
		t.Run(tc.table, func(t *testing.T) {
			t.Parallel()

			got, err := rn.PartitionTargets(ctx, fakeRef(tc.table), nil, base)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			if len(got) != len(tc.want) {
				t.Fatalf("targets = %+v, want %+v", got, tc.want)
			}

			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("target %d = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// requireFilterDryRun refuses dry runs without a filter on dt, as
// BigQuery does for a table with require_partition_filter.
type requireFilterDryRun struct {
	sqls []string
}

func (d *requireFilterDryRun) ReferencedTables(_ context.Context, req bq.QueryRequest) ([]bq.TableRef, error) {
	d.sqls = append(d.sqls, req.SQL)

	if !strings.Contains(req.SQL, "`dt` >= DATE '0001-01-01'") {
		return nil, &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: "Cannot query over table 'p.d.t_day' " +
			"without a filter over column(s) 'dt' that can be used for partition elimination"}
	}

	return []bq.TableRef{{Project: "p", Dataset: "d", Table: "t_day"}, {Project: "p", Dataset: "d", Table: "t_plain"}}, nil
}

func TestViewBaseTablesThroughRequiredFilter(t *testing.T) {
	t.Parallel()

	view := bq.TableRef{Project: "p", Dataset: "d", Table: "v"}
	meta := &bigquery.Table{Type: "VIEW", Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "dt", Type: "DATE"}, {Name: "id", Type: "INTEGER"},
	}}}

	dr := &requireFilterDryRun{}

	got, err := viewBaseTables(context.Background(), dr, view, meta, bq.QueryRequest{Project: "p"})
	if err != nil {
		t.Fatal(err)
	}

	want := []bq.TableRef{{Project: "p", Dataset: "d", Table: "t_day"}, {Project: "p", Dataset: "d", Table: "t_plain"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] || len(dr.sqls) != 2 {
		t.Fatalf("tables = %v after %q", got, dr.sqls)
	}

	// Without the column, the error's table is all there is to list.
	meta.Schema.Fields = meta.Schema.Fields[1:]
	dr = &requireFilterDryRun{}

	got, err = viewBaseTables(context.Background(), dr, view, meta, bq.QueryRequest{Project: "p"})
	if err != nil || len(got) != 1 || got[0] != want[0] || len(dr.sqls) != 1 {
		t.Fatalf("tables = %v, %v after %q", got, err, dr.sqls)
	}
}

func TestPartitionsListing(t *testing.T) {
	t.Parallel()

	rn, be := newPartitionsRunner(t)
	base := bq.QueryRequest{Project: FakeProject, Location: "US", MaxBytesBilled: 1 << 30, Labels: map[string]string{"team": "x"}}

	s := wait(t, rn.Partitions(PartitionTarget{Table: fakeRef("events"), Unit: UnitDay, Readable: true}, base, PartitionSnapshot{}))
	if s.State != RunDone || s.Err != nil || s.Grid == nil || s.Kind != RunKindPreview || s.Title != "Partitions of "+FakeProject+".analytics.events" {
		t.Fatalf("snapshot = %v %v %q", s.State, s.Err, s.Title)
	}

	if n, _, complete := s.Grid.Size(); n != FakePartitions || !complete {
		t.Fatalf("rows = %d, complete %v", n, complete)
	}

	if row, err := s.Grid.Row(0); err != nil || row[0] != "2026-12-10" {
		t.Errorf("first row = %v, %v; want the newest day first", row, err)
	}

	req := be.last(t)
	if !strings.Contains(req.SQL, "`"+FakeProject+".analytics.INFORMATION_SCHEMA.PARTITIONS`") || req.Location != "US" ||
		req.MaxBytesBilled != 1<<30 || req.Labels[LabelOp] != "partitions" || req.Labels["team"] != "x" {
		t.Errorf("request = %+v", req)
	}
}

func TestPartitionsFromSnapshot(t *testing.T) {
	t.Parallel()

	rn, be := newPartitionsRunner(t)
	base := bq.QueryRequest{Project: FakeProject, Location: "US"}
	hidden := PartitionTarget{Table: bq.TableRef{Project: FakeProject, Dataset: "secret", Table: "forbidden"}}

	// Without a copy configured, the listing says what to set.
	s := wait(t, rn.Partitions(hidden, base, PartitionSnapshot{}))
	if !errors.Is(s.Err, ErrNoPartitionsSource) || !strings.Contains(s.Err.Error(), "information_schema_partitions_table") {
		t.Fatalf("err = %v", s.Err)
	}

	s = wait(t, rn.Partitions(hidden, base, PartitionSnapshot{ID: FakePartitionsCopy, Partition: "updated_at"}))
	if s.State != RunDone || s.Err != nil || !strings.HasSuffix(s.Title, ", from "+FakePartitionsCopy) {
		t.Fatalf("snapshot = %v %v %q", s.State, s.Err, s.Title)
	}

	req := be.last(t)
	if req.Location != "EU" || !strings.Contains(req.SQL, "FROM `"+FakePartitionsCopy+"`") ||
		!strings.Contains(req.SQL, "`table_id` = 'forbidden'") || !strings.Contains(req.SQL, "QUALIFY `updated_at` = MAX(`updated_at`) OVER ()") {
		t.Errorf("request = %s in %s", req.SQL, req.Location)
	}

	// A copy missing a column fails naming it.
	s = wait(t, rn.Partitions(hidden, base, PartitionSnapshot{ID: FakePartitionsCopy, Partition: "snapshot_day"}))
	if s.Err == nil || !strings.Contains(s.Err.Error(), "no partition column snapshot_day") {
		t.Errorf("err = %v", s.Err)
	}
}

func TestPartitionLabelSQL(t *testing.T) {
	t.Parallel()

	for unit, want := range map[PartitionUnit]string{
		UnitDay:   "COALESCE(FORMAT_DATE('%F', SAFE.PARSE_DATE('%Y%m%d', id)), id)",
		UnitHour:  "COALESCE(FORMAT_DATETIME('%F %H:00', SAFE.PARSE_DATETIME('%Y%m%d%H', id)), id)",
		UnitMonth: "COALESCE(FORMAT_DATE('%Y-%m', SAFE.PARSE_DATE('%Y%m', id)), id)",
		UnitYear:  "id",
		UnitRange: "id",
	} {
		if got := partitionLabelSQL("id", unit); got != want {
			t.Errorf("%s: %s, want %s", unit, got, want)
		}
	}

	if got := partitionLabelSQL("id", UnitUnknown); !strings.HasPrefix(got, "CASE LENGTH(id) WHEN 10 THEN COALESCE(FORMAT_DATETIME") {
		t.Errorf("unknown: %s", got)
	}
}

func TestPartitionsSQL(t *testing.T) {
	t.Parallel()

	got := partitionsSQL(PartitionTarget{Table: bq.TableRef{Project: "p-1", Dataset: "d", Table: "it's"}, Unit: UnitRange})
	want := "SELECT partition_id AS `partition`, total_rows, total_logical_bytes, total_billable_bytes, last_modified_time, storage_tier\n" +
		"FROM `p-1.d.INFORMATION_SCHEMA.PARTITIONS`\n" +
		"WHERE table_name = 'it\\'s'\n" +
		"ORDER BY SAFE_CAST(partition_id AS INT64) DESC NULLS FIRST, partition_id DESC\n" +
		"LIMIT 10000"

	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestSnapshotColumnsOf(t *testing.T) {
	t.Parallel()

	schema := func(fields ...string) *bigquery.Table {
		t := &bigquery.Table{Schema: &bigquery.TableSchema{}}
		for _, f := range fields {
			name, typ, _ := strings.Cut(f, ":")
			t.Schema.Fields = append(t.Schema.Fields, &bigquery.TableFieldSchema{Name: name, Type: typ})
		}

		return t
	}

	// INFORMATION_SCHEMA's own names, a TIMESTAMP snapshot column.
	c, err := snapshotColumnsOf(schema("table_catalog:STRING", "table_schema:STRING", "TABLE_NAME:STRING",
		"partition_id:STRING", "total_rows:INTEGER", "snapshot_ts:TIMESTAMP"), "snapshot_ts")
	if err != nil || c.project != "table_catalog" || c.table != "TABLE_NAME" || len(c.stats) != 1 || c.partitionIsDate {
		t.Fatalf("columns = %+v, %v", c, err)
	}

	sql := snapshotPartitionsSQL(bq.TableRef{Project: "m", Dataset: "d", Table: "copy"}, c,
		PartitionTarget{Table: bq.TableRef{Project: "p", Dataset: "d", Table: "t"}})
	if !strings.Contains(sql, "DATE(`snapshot_ts`) BETWEEN DATE_SUB(CURRENT_DATE(), INTERVAL 2 DAY) AND DATE_SUB(CURRENT_DATE(), INTERVAL 1 DAY)") ||
		!strings.Contains(sql, "CASE LENGTH(`partition_id`)") {
		t.Errorf("sql = %s", sql)
	}

	// Without a snapshot column the copy is read whole.
	c, err = snapshotColumnsOf(schema("project_id:STRING", "dataset_id:STRING", "table_id:STRING", "partition_id:STRING"), "")
	if err != nil || strings.Contains(snapshotPartitionsSQL(bq.TableRef{}, c, PartitionTarget{}), "QUALIFY") {
		t.Errorf("columns = %+v, %v", c, err)
	}

	if _, err := snapshotColumnsOf(schema("project_id:STRING", "partition_id:STRING"), ""); err == nil ||
		!strings.Contains(err.Error(), "dataset_id or table_schema") {
		t.Errorf("err = %v, want the missing columns named", err)
	}
}
