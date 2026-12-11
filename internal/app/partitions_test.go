package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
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
			{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", ColumnType: "TIMESTAMP", Readable: true},
		}},
		{table: "users", err: ErrNotPartitioned},
		// A view lists the base table the dry run names.
		{table: "v_active_users", want: []PartitionTarget{
			{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", ColumnType: "TIMESTAMP", Readable: true},
		}},
		// users is not partitioned; both others are, and the view has
		// their column, so the dry run's order stands.
		{table: "v_joined", want: []PartitionTarget{
			{Table: fakeRef("sessions_hourly"), Unit: UnitHour, Column: "created_at", ColumnType: "TIMESTAMP", Readable: true, Exposed: true},
			{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", ColumnType: "TIMESTAMP", Readable: true, Exposed: true},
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

	got, _, err := viewBaseTables(context.Background(), dr, view, meta, bq.QueryRequest{Project: "p"})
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

	got, _, err = viewBaseTables(context.Background(), dr, view, meta, bq.QueryRequest{Project: "p"})
	if err != nil || len(got) != 1 || got[0] != want[0] || len(dr.sqls) != 1 {
		t.Fatalf("tables = %v, %v after %q", got, err, dr.sqls)
	}
}

// manyTables is a view's dry run naming n base tables, t0 to t(n-1),
// and their metadata: day-partitioned when partitioned says so, and
// failing with err when err has an entry for it.
type manyTables struct {
	*FakeBackend // the rest of a backend, unused

	n           int
	partitioned func(i int) bool
	errs        map[string]error
}

func (m manyTables) ReferencedTables(context.Context, bq.QueryRequest) ([]bq.TableRef, error) {
	refs := make([]bq.TableRef, m.n)
	for i := range refs {
		refs[i] = bq.TableRef{Project: "p", Dataset: "d", Table: fmt.Sprintf("t%d", i)}
	}

	return refs, nil
}

func (m manyTables) GetTable(_ context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	if err := m.errs[ref.Table]; err != nil {
		return nil, err
	}

	i, _ := strconv.Atoi(strings.TrimPrefix(ref.Table, "t"))
	if m.partitioned != nil && m.partitioned(i) {
		return &bigquery.Table{Type: "TABLE", TimePartitioning: &bigquery.TimePartitioning{Type: "DAY", Field: "dt"}}, nil
	}

	return &bigquery.Table{Type: "TABLE"}, nil
}

func manyTablesRunner(m manyTables) *Runner {
	m.FakeBackend = &FakeBackend{}

	return NewRunner(RunnerOptions{Backend: m, Metadata: m, Post: func(fn func()) { fn() }})
}

var viewMeta = &bigquery.Table{Type: "VIEW", Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
	{Name: "dt", Type: "DATE"},
}}}

// The plan looks up at most maxViewBaseTables tables and offers at most
// maxPartitionTargets; a partitioned table past either cut is left out,
// never one before it.
func TestPartitionTargetsBounds(t *testing.T) {
	t.Parallel()

	view := bq.TableRef{Project: "p", Dataset: "d", Table: "v"}
	last := func(n int) func(int) bool { return func(i int) bool { return i == n-1 } }

	for _, tc := range []struct {
		name    string
		m       manyTables
		targets int
		err     error
	}{
		{"partitioned past maxPartitionTargets found", manyTables{n: maxPartitionTargets + 2, partitioned: last(maxPartitionTargets + 2)}, 1, nil},
		{"last of maxViewBaseTables found", manyTables{n: maxViewBaseTables, partitioned: last(maxViewBaseTables)}, 1, nil},
		{"one past maxViewBaseTables left out", manyTables{n: maxViewBaseTables + 1, partitioned: last(maxViewBaseTables + 1)}, 0, ErrNotPartitioned},
		{"maxPartitionTargets offered", manyTables{n: maxPartitionTargets, partitioned: func(int) bool { return true }}, maxPartitionTargets, nil},
		{"one past maxPartitionTargets cut", manyTables{n: maxPartitionTargets + 1, partitioned: func(int) bool { return true }}, maxPartitionTargets, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := manyTablesRunner(tc.m).PartitionTargets(context.Background(), view, viewMeta, bq.QueryRequest{Project: "p"})
			if !errors.Is(err, tc.err) || len(got) != tc.targets {
				t.Fatalf("targets = %d, %v; want %d, %v", len(got), err, tc.targets, tc.err)
			}
		})
	}
}

// A base table whose lookup fails for another reason than access is
// skipped; the plan fails only when nothing else is left.
func TestPartitionTargetsSkipFailedLookup(t *testing.T) {
	t.Parallel()

	view := bq.TableRef{Project: "p", Dataset: "d", Table: "v"}
	boom := errors.New("backend error")
	m := manyTables{n: 2, partitioned: func(i int) bool { return i == 1 }, errs: map[string]error{"t0": boom}}

	got, err := manyTablesRunner(m).PartitionTargets(context.Background(), view, viewMeta, bq.QueryRequest{Project: "p"})
	if err != nil || len(got) != 1 || got[0].Table.Table != "t1" {
		t.Fatalf("targets = %+v, %v; want t1 alone", got, err)
	}

	m.errs["t1"] = boom

	if _, err = manyTablesRunner(m).PartitionTargets(context.Background(), view, viewMeta, bq.QueryRequest{Project: "p"}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the lookup's", err)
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

	// The copy holds current rows: it is read whole, but for partitions
	// without rows, with its own names for the counts. Its partitioning
	// columns, the same on every row, are left out.
	snap := PartitionSnapshot{ID: FakePartitionsCopy}

	s = wait(t, rn.Partitions(hidden, base, snap))
	if s.State != RunDone || s.Err != nil || !strings.HasSuffix(s.Title, ", from "+FakePartitionsCopy) {
		t.Fatalf("snapshot = %v %v %q", s.State, s.Err, s.Title)
	}

	req := be.last(t)
	if req.Location != "EU" || !strings.Contains(req.SQL, "FROM `"+FakePartitionsCopy+"`") ||
		!strings.Contains(req.SQL, "`table_id` = 'forbidden' AND `records` > 0\n") || strings.Contains(req.SQL, "updated_at") ||
		!strings.Contains(req.SQL, "`records`, `bytes`\nFROM") || strings.Contains(req.SQL, "cluster_column") {
		t.Errorf("request = %s in %s", req.SQL, req.Location)
	}

	if row, err := s.Grid.Row(0); err != nil || row[0] != "2026-12-10" || len(row) != 3 {
		t.Errorf("first row = %v, %v", row, err)
	}

	// Query Partitions reads the partition column from one row of the copy.
	col, err := rn.CopyPartitionColumn(context.Background(), hidden, base, snap)
	if err != nil || col != (PartitionColumn{Name: "created_at", Type: "TIMESTAMP"}) {
		t.Errorf("partition column = %+v, %v", col, err)
	}

	if req := be.last(t); req.Location != "EU" || !strings.HasSuffix(req.SQL, "IS NOT NULL\nLIMIT 1") ||
		req.Labels[LabelOp] != "partitions" {
		t.Errorf("column request = %s in %s, labels %v", req.SQL, req.Location, req.Labels)
	}
}

// A listing reads its rows over REST, never through a Storage session:
// here a session never answers, as one did on a work Mac, where the tab
// then showed Running for minutes after its 2.5 s job.
func TestPartitionsReadRowsOverREST(t *testing.T) {
	t.Parallel()

	var opened atomic.Int32

	fake := &FakeBackend{}
	rn := NewRunner(RunnerOptions{
		Backend: &capturingBackend{FakeBackend: fake}, Metadata: fake, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		Storage: func(ctx context.Context, _ bq.TableRef) (StorageSession, error) {
			opened.Add(1)
			<-ctx.Done()

			return nil, ctx.Err()
		},
	})
	base := bq.QueryRequest{Project: FakeProject, Location: "US"}

	for _, tc := range []struct {
		target PartitionTarget
		snap   PartitionSnapshot
	}{
		{PartitionTarget{Table: fakeRef("events"), Unit: UnitDay, Readable: true}, PartitionSnapshot{}},
		{PartitionTarget{Table: bq.TableRef{Project: FakeProject, Dataset: "secret", Table: "forbidden"}}, PartitionSnapshot{ID: FakePartitionsCopy}},
	} {
		s := wait(t, rn.Partitions(tc.target, base, tc.snap))
		if n, _, complete := s.Grid.Size(); s.State != RunDone || n != FakePartitions || !complete {
			t.Errorf("%s: %v %v, %d rows", tc.target.Table, s.State, s.Err, n)
		}
	}

	if n := opened.Load(); n != 0 {
		t.Errorf("%d Storage sessions opened", n)
	}
}

// A listing whose query does not finish fails with ErrPartitionsTimeout
// instead of running on.
func TestPartitionsTimeout(t *testing.T) {
	t.Parallel()

	rn, be := newPartitionsRunner(t)
	rn.partitionsTimeout = 50 * time.Millisecond
	be.QueryHold = make(chan struct{}) // never released

	s := wait(t, rn.Partitions(PartitionTarget{Table: fakeRef("events"), Unit: UnitDay, Readable: true},
		bq.QueryRequest{Project: FakeProject, Location: "US"}, PartitionSnapshot{}))
	if s.State != RunFailed || !errors.Is(s.Err, ErrPartitionsTimeout) {
		t.Errorf("state %v, err %v; want ErrPartitionsTimeout", s.State, s.Err)
	}
}

// deniedSchemaBackend refuses every INFORMATION_SCHEMA.PARTITIONS
// query, as BigQuery does for a caller with tables.get on a table but no
// metadata access to its dataset.
type deniedSchemaBackend struct{ *capturingBackend }

func (d deniedSchemaBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	res, err := d.capturingBackend.Query(ctx, req)
	if strings.Contains(req.SQL, "INFORMATION_SCHEMA.PARTITIONS") {
		return nil, &bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied"}
	}

	return res, err
}

// A readable table whose INFORMATION_SCHEMA is denied lists from the
// copy when one is configured, and fails as denied when none is.
func TestPartitionsFallBackToSnapshot(t *testing.T) {
	t.Parallel()

	fake := &FakeBackend{}
	be := &capturingBackend{FakeBackend: fake}
	rn := NewRunner(RunnerOptions{
		Backend: deniedSchemaBackend{be}, Metadata: fake, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})
	base := bq.QueryRequest{Project: FakeProject, Location: "US"}
	events := PartitionTarget{Table: fakeRef("events"), Unit: UnitDay, Column: "created_at", Readable: true}

	s := wait(t, rn.Partitions(events, base, PartitionSnapshot{ID: FakePartitionsCopy}))
	if s.State != RunDone || s.Err != nil || !strings.HasSuffix(s.Title, ", from "+FakePartitionsCopy) {
		t.Fatalf("snapshot = %v %v %q", s.State, s.Err, s.Title)
	}

	if req := be.last(t); !strings.Contains(req.SQL, "FROM `"+FakePartitionsCopy+"`") || len(be.reqs) != 2 {
		t.Errorf("%d requests, last %s", len(be.reqs), req.SQL)
	}

	s = wait(t, rn.Partitions(events, base, PartitionSnapshot{}))
	if s.State != RunFailed || !unreadable(s.Err) {
		t.Errorf("without a copy: %v %v", s.State, s.Err)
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
		"WHERE table_name = 'it\\'s' AND total_rows > 0\n" +
		"ORDER BY partition_id = '__NULL__', SAFE_CAST(partition_id AS INT64) DESC NULLS FIRST, partition_id DESC\n" +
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

	// INFORMATION_SCHEMA's own names; a column the copy adds is left out.
	c, err := snapshotColumnsOf(schema("table_catalog:STRING", "table_schema:STRING", "TABLE_NAME:STRING",
		"partition_id:STRING", "total_rows:INTEGER", "snapshot_ts:TIMESTAMP"))
	if err != nil || c.project != "table_catalog" || c.table != "TABLE_NAME" || len(c.stats) != 1 || c.rows != "total_rows" ||
		c.partitionColumn != "" {
		t.Fatalf("columns = %+v, %v", c, err)
	}

	want := "SELECT CASE LENGTH(`partition_id`) WHEN 10"
	sql := snapshotPartitionsSQL(bq.TableRef{Project: "m", Dataset: "d", Table: "copy"}, c,
		PartitionTarget{Table: bq.TableRef{Project: "p", Dataset: "d", Table: "t"}})

	if !strings.HasPrefix(sql, want) || strings.Contains(sql, "snapshot_ts") || strings.Contains(sql, "QUALIFY") ||
		!strings.Contains(sql, " AND `total_rows` > 0\n") {
		t.Errorf("sql = %s", sql)
	}

	// The shorter names, and the partitioning columns: an INT64
	// partition's ID stays as it is. Counts in another case read under
	// their lowercase names, which the tab's formats look for. The
	// partitioning columns, the same on every row of a table, are left
	// out, and partitions without rows too.
	c, err = snapshotColumnsOf(schema("project_id:STRING", "dataset_id:STRING", "table_id:STRING", "partition_id:STRING",
		"RECORDS:INTEGER", "bytes:INTEGER", "Partition_Column:STRING", "partition_type:STRING", "cluster_column:STRING"))
	if err != nil || len(c.stats) != 2 || c.rows != "RECORDS" || c.partitionColumn != "Partition_Column" {
		t.Fatalf("columns = %+v, %v", c, err)
	}

	sql = snapshotPartitionsSQL(bq.TableRef{}, c, PartitionTarget{})
	if !strings.HasPrefix(sql, "SELECT IF(`partition_type` = 'INT64', `partition_id`, CASE LENGTH(") ||
		!strings.Contains(sql, ", `RECORDS` AS `records`, `bytes`\nFROM") || !strings.Contains(sql, " AND `RECORDS` > 0\n") ||
		strings.Contains(sql, "cluster_column") || strings.Contains(sql, "Partition_Column") {
		t.Errorf("sql = %s", sql)
	}

	// The partition column is read once, from one row.
	table := bq.TableRef{Project: "p", Dataset: "d", Table: "t"}
	if got, want := copyPartitionColumnSQL(bq.TableRef{Project: "m", Dataset: "d", Table: "copy"}, c, table),
		"SELECT `Partition_Column`, `partition_type`\nFROM `m.d.copy`\n"+
			"WHERE `project_id` = 'p' AND `dataset_id` = 'd' AND `table_id` = 't' AND `Partition_Column` IS NOT NULL\nLIMIT 1"; got != want {
		t.Errorf("column sql =\n%s\nwant\n%s", got, want)
	}

	if _, err := snapshotColumnsOf(schema("project_id:STRING", "partition_id:STRING")); err == nil ||
		!strings.Contains(err.Error(), "dataset_id or table_schema") {
		t.Errorf("err = %v, want the missing columns named", err)
	}
}

func TestPartitionsCopyOf(t *testing.T) {
	t.Parallel()

	ref := bq.TableRef{Project: "m", Dataset: "meta", Table: "partitions"}
	copyOf := func(part string, fields ...string) *bigquery.Table {
		t := &bigquery.Table{Location: "EU", Schema: &bigquery.TableSchema{}}
		for _, f := range append([]string{"project_id:STRING", "dataset_id:STRING", "table_id:STRING", "partition_id:STRING"}, fields...) {
			name, typ, _ := strings.Cut(f, ":")
			t.Schema.Fields = append(t.Schema.Fields, &bigquery.TableFieldSchema{Name: name, Type: typ})
		}

		switch part {
		case "":
		case "ingestion":
			t.TimePartitioning = &bigquery.TimePartitioning{Type: "DAY"}
		default:
			t.TimePartitioning = &bigquery.TimePartitioning{Type: "DAY", Field: part}
		}

		return t
	}

	tests := []struct {
		name                     string
		meta                     *bigquery.Table
		timeCol, timeType        string
		partCol, partType, error string
	}{
		{
			name:    "last_modified_time and a partition column",
			meta:    copyOf("updated_at", "last_modified_time:TIMESTAMP", "updated_at:TIMESTAMP"),
			timeCol: "last_modified_time", timeType: "TIMESTAMP", partCol: "updated_at", partType: "TIMESTAMP",
		},
		{
			name:    "the user's shape: partitioned by updated_at",
			meta:    copyOf("updated_at", "updated_at:TIMESTAMP"),
			timeCol: "updated_at", timeType: "TIMESTAMP", partCol: "updated_at", partType: "TIMESTAMP",
		},
		{
			name:    "a DATE partition column",
			meta:    copyOf("updated_at", "updated_at:DATE"),
			timeCol: "updated_at", timeType: "DATE", partCol: "updated_at", partType: "DATE",
		},
		{
			name:    "an INT64 last_modified_time falls back to the partition column",
			meta:    copyOf("updated_at", "last_modified_time:INTEGER", "updated_at:DATETIME"),
			timeCol: "updated_at", timeType: "DATETIME", partCol: "updated_at", partType: "DATETIME",
		},
		{
			name:    "ingestion-time partitioning",
			meta:    copyOf("ingestion", "last_modified_time:TIMESTAMP"),
			timeCol: "last_modified_time", timeType: "TIMESTAMP",
		},
		{
			name:  "neither",
			meta:  copyOf("ingestion", "last_modified_time:INTEGER"),
			error: "no last_modified_time column and no TIMESTAMP, DATETIME or DATE time-partitioning column",
		},
		{
			name: "not a copy",
			meta: &bigquery.Table{Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
				{Name: "project_id", Type: "STRING"}, {Name: "partition_id", Type: "STRING"}, {Name: "updated_at", Type: "TIMESTAMP"},
			}}},
			error: "dataset_id or table_schema",
		},
	}

	for _, tc := range tests {
		got, err := PartitionsCopyOf(ref, tc.meta, 1<<30)
		if tc.error != "" {
			if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.error)
			}

			continue
		}

		want := catalog.PartitionsCopy{
			Table: catalog.TableRef{Project: "m", Dataset: "meta", Table: "partitions"}, Location: "EU",
			ProjectColumn: "project_id", DatasetColumn: "dataset_id", TableColumn: "table_id",
			TimeColumn: tc.timeCol, TimeType: tc.timeType, PartitionColumn: tc.partCol, PartitionType: tc.partType,
			MaxBytesBilled: 1 << 30,
		}
		if err != nil || got != want {
			t.Errorf("%s:\n got  %+v, %v\n want %+v", tc.name, got, err, want)
		}
	}

	// Control: the time columns change nothing in the Partitions tab's SQL.
	target := PartitionTarget{Table: bq.TableRef{Project: "p", Dataset: "d", Table: "t"}}
	fields := []string{"records:INTEGER", "last_modified_time:TIMESTAMP", "updated_at:TIMESTAMP"}
	plain, err := snapshotColumnsOf(copyOf("", fields...))
	timed, err2 := snapshotColumnsOf(copyOf("updated_at", fields...))
	if err != nil || err2 != nil || timed.partField != "updated_at" {
		t.Fatalf("columns: %v, %v, %+v", err, err2, timed)
	}

	want := "SELECT CASE LENGTH(`partition_id`) WHEN 10 THEN COALESCE(FORMAT_DATETIME"
	if a, b := snapshotPartitionsSQL(ref, plain, target), snapshotPartitionsSQL(ref, timed, target); a != b || !strings.HasPrefix(a, want) {
		t.Errorf("the time columns changed the tab's SQL:\n%s\n---\n%s", a, b)
	}

	if got := snapshotPartitionsSQL(ref, timed, target); got != wantTimedCopySQL {
		t.Errorf("the tab's SQL for a copy with time columns:\n%s\nwant\n%s", got, wantTimedCopySQL)
	}

	// INFORMATION_SCHEMA's own naming.
	meta := copyOf("updated_at", "updated_at:TIMESTAMP")
	for i, n := range []string{"table_catalog", "table_schema", "table_name"} {
		meta.Schema.Fields[i].Name = n
	}

	got, err := PartitionsCopyOf(ref, meta, 0)
	if err != nil || got.ProjectColumn != "table_catalog" || got.DatasetColumn != "table_schema" || got.TableColumn != "table_name" {
		t.Errorf("INFORMATION_SCHEMA naming: %+v, %v", got, err)
	}
}

// wantTimedCopySQL is the Partitions tab's SQL for a copy with time columns: the
// tab's own listing, which the columns catalog times read leave unchanged.
const wantTimedCopySQL = "SELECT CASE LENGTH(`partition_id`) WHEN 10 THEN COALESCE(FORMAT_DATETIME('%F %H:00', SAFE.PARSE_DATETIME('%Y%m%d%H', `partition_id`)), `partition_id`) " +
	"WHEN 8 THEN COALESCE(FORMAT_DATE('%F', SAFE.PARSE_DATE('%Y%m%d', `partition_id`)), `partition_id`) " +
	"WHEN 6 THEN COALESCE(FORMAT_DATE('%Y-%m', SAFE.PARSE_DATE('%Y%m', `partition_id`)), `partition_id`) " +
	"ELSE `partition_id` END AS `partition`, `records`, `last_modified_time`\n" +
	"FROM `m.meta.partitions`\n" +
	"WHERE `project_id` = 'p' AND `dataset_id` = 'd' AND `table_id` = 't' AND `records` > 0\n" +
	"ORDER BY `partition_id` = '__NULL__', SAFE_CAST(`partition_id` AS INT64) DESC NULLS FIRST, `partition_id` DESC\n" +
	"LIMIT 10000"
