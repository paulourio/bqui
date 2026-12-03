package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// partitionedBackend plays BigQuery for a view over tables that require
// a partition filter: a query of the view fails, naming the first such
// table whose column has no ">=" condition, until all have one. Each
// table's latest partition is partitions[table]; the view has the
// columns viewCols.
type partitionedBackend struct {
	FakeBackend

	tables     []string          // tables the view reads that require a filter, in order
	columns    map[string]string // table → its partitioning column
	partitions map[string]string // table → latest partition ID ("" for none)
	viewCols   []string
	rangePart  bool          // tables are integer-range partitioned
	ignore     bool          // conditions never satisfy the requirement
	probeDelay time.Duration // added to dry runs and partitions lookups (the plan, not the preview query)
	denied     bool          // the tables are out of reach (an authorized view): 403 on their metadata and partitions

	mu   sync.Mutex
	reqs []bq.QueryRequest
}

func newPartitionedBackend(tables ...string) *partitionedBackend {
	b := &partitionedBackend{
		tables: tables, columns: map[string]string{}, partitions: map[string]string{}, viewCols: []string{"id"},
	}

	for _, t := range tables {
		b.columns[t] = "dt_" + t
		b.partitions[t] = "20261201"
		b.viewCols = append(b.viewCols, "DT_"+strings.ToUpper(t)) // the view's own spelling
	}

	return b
}

func tableOf(name string) bq.TableRef {
	return bq.TableRef{Project: FakeProject, Dataset: "raw", Table: name}
}

func (b *partitionedBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	b.mu.Lock()
	b.reqs = append(b.reqs, req)
	b.mu.Unlock()

	if b.probeDelay > 0 && (req.DryRun || strings.Contains(req.SQL, "INFORMATION_SCHEMA.PARTITIONS")) {
		select {
		case <-time.After(b.probeDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if b.denied && strings.Contains(req.SQL, "INFORMATION_SCHEMA.PARTITIONS") {
		return nil, deniedErr()
	}

	if strings.Contains(req.SQL, "INFORMATION_SCHEMA.PARTITIONS") {
		for t, id := range b.partitions {
			if strings.Contains(req.SQL, "table_name = '"+t+"'") {
				if id == "" {
					return &bq.QueryResult{Statement: "SELECT"}, nil
				}

				return &bq.QueryResult{Statement: "SELECT", RawRows: []byte(`[{"f":[{"v":"` + id + `"}]}]`), TotalRows: 1}, nil
			}
		}

		return nil, errors.New("unexpected partitions query: " + req.SQL)
	}

	for _, t := range b.tables {
		sql := strings.ToLower(req.SQL)
		if b.ignore || !strings.Contains(sql, "`dt_"+t+"` >= ") && !strings.Contains(sql, "`dt_"+t+"` < ") {
			return nil, &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: fmt.Sprintf(
				"Cannot query over table '%s' without a filter over column(s) '%s' that can be used for partition elimination",
				tableOf(t), b.columns[t])}
		}
	}

	if req.DryRun {
		return &bq.QueryResult{DryRun: true, BytesProc: 4096}, nil
	}

	return b.FakeBackend.Query(ctx, req)
}

func (b *partitionedBackend) GetTable(ctx context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	if ref.Dataset == "raw" && b.denied {
		return nil, deniedErr()
	}

	if ref.Dataset == "raw" {
		t := &bigquery.Table{Type: "TABLE"}
		if b.rangePart {
			t.RangePartitioning = &bigquery.RangePartitioning{Field: b.columns[ref.Table]}
		} else {
			t.TimePartitioning = &bigquery.TimePartitioning{Type: "DAY", Field: b.columns[ref.Table]}
		}

		return t, nil
	}

	if ref == viewRef(1) {
		t := &bigquery.Table{Type: "VIEW", Schema: &bigquery.TableSchema{}}
		for _, c := range b.viewCols {
			t.Schema.Fields = append(t.Schema.Fields, &bigquery.TableFieldSchema{Name: c, Type: "DATE"})
		}

		return t, nil
	}

	return b.FakeBackend.GetTable(ctx, ref)
}

func (b *partitionedBackend) sent() []bq.QueryRequest {
	b.mu.Lock()
	defer b.mu.Unlock()

	return append([]bq.QueryRequest(nil), b.reqs...)
}

func partitionedRunner(t *testing.T, be *partitionedBackend) *Runner {
	t.Helper()

	return NewRunner(RunnerOptions{Backend: be, Metadata: be, SpillDir: t.TempDir(), Post: func(fn func()) { fn() }})
}

// A view over a table that requires a partition filter previews its
// latest partition: the first query fails, the plan finds the partition,
// and the preview runs again with the filter on the view's column, its
// title saying so. The partitions lookup carries the preview's byte
// limit and labels.
func TestPreviewQueryAddsPartitionFilter(t *testing.T) {
	be := newPartitionedBackend("events")
	rn := partitionedRunner(t, be)

	s := wait(t, rn.PreviewQuery(viewRef(1), bq.QueryRequest{Project: "bill", MaxBytesBilled: 1 << 30}, time.Minute))
	if s.State != RunDone || s.Err != nil {
		t.Fatalf("state %v, err %v", s.State, s.Err)
	}

	reqs := be.sent()
	last := reqs[len(reqs)-1]

	//nolint:unqueryvet // the SQL a preview runs
	want := "SELECT * FROM `bqui-demo.analytics.v_1` WHERE `DT_EVENTS` >= '2026-12-01' LIMIT 128"
	if last.SQL != want || last.DryRun {
		t.Errorf("last query %q (dry %v), want %q", last.SQL, last.DryRun, want)
	}

	if !strings.Contains(s.Title, "DT_EVENTS >= '2026-12-01'") {
		t.Errorf("title %q does not name the filter", s.Title)
	}

	var lookups int

	for _, r := range reqs {
		if !strings.Contains(r.SQL, "INFORMATION_SCHEMA.PARTITIONS") {
			continue
		}

		lookups++

		if r.DryRun || r.MaxBytesBilled != 1<<30 || r.Project != "bill" || r.Labels["bqui-op"] != "preview" {
			t.Errorf("partitions lookup %+v", r)
		}
	}

	if lookups != 1 {
		t.Errorf("%d partitions lookups, want 1", lookups)
	}

	// A second preview uses the cached plan: one query, filtered.
	before := len(be.sent())

	if s := wait(t, rn.PreviewQuery(viewRef(1), bq.QueryRequest{Project: "bill"}, time.Minute)); s.Err != nil {
		t.Fatal(s.Err)
	}

	if again := be.sent()[before:]; len(again) != 1 || again[0].SQL != want {
		t.Errorf("second preview sent %d requests: %+v", len(again), again)
	}
}

// The preview timeout bounds the preview's queries only: finding the
// filters (dry runs and the partitions lookup, 3 × 400 ms here) does not
// count against it. Control: a preview query slower than the timeout
// still fails with ErrPreviewTimeout.
func TestPreviewTimeoutExcludesFilterPlanning(t *testing.T) {
	const timeout = 800 * time.Millisecond // the fake query takes 600 ms

	be := newPartitionedBackend("events")
	be.probeDelay = 400 * time.Millisecond

	start := time.Now()

	s := wait(t, partitionedRunner(t, be).PreviewQuery(viewRef(1), bq.QueryRequest{Project: "p"}, timeout))
	if s.State != RunDone || s.Err != nil {
		t.Fatalf("state %v, err %v after %s; want the planning outside the %s timeout", s.State, s.Err, time.Since(start), timeout)
	}

	if took := time.Since(start); took < timeout {
		t.Fatalf("took %s; the planning should have outlasted the %s timeout for this test to mean anything", took, timeout)
	}

	slow := newPartitionedBackend("events")
	slow.QueryHold = make(chan struct{}) // the preview query never finishes

	s = wait(t, partitionedRunner(t, slow).PreviewQuery(viewRef(1), bq.QueryRequest{Project: "p"}, timeout))
	if !errors.Is(s.Err, ErrPreviewTimeout) {
		t.Errorf("slow preview query: state %v, err %v; want ErrPreviewTimeout", s.State, s.Err)
	}
}

// Control: a view without the requirement sends one query, unfiltered.
func TestPreviewQueryWithoutRequirement(t *testing.T) {
	be := newPartitionedBackend()
	rn := partitionedRunner(t, be)

	if s := wait(t, rn.PreviewQuery(viewRef(1), bq.QueryRequest{Project: "bill"}, time.Minute)); s.Err != nil {
		t.Fatal(s.Err)
	}

	if reqs := be.sent(); len(reqs) != 1 || strings.Contains(reqs[0].SQL, "WHERE") || reqs[0].DryRun {
		t.Errorf("sent %+v", reqs)
	}
}

// The estimate plans the filters, and its text says which partition the
// preview shows.
func TestPreviewEstimatePlansFilters(t *testing.T) {
	be := newPartitionedBackend("events", "clicks")
	rn := partitionedRunner(t, be)

	plan, err := rn.EstimatePreview(context.Background(), viewRef(1), bq.QueryRequest{Project: "bill"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(plan.Filters) != 2 || plan.Bytes != 4096 {
		t.Fatalf("plan %+v", plan)
	}

	text := EstimateText(plan, 0, nil)
	if !strings.HasPrefix(text, "Shows the most recent data of bqui-demo.raw.events (DT_EVENTS >= '2026-12-01'), "+
		"bqui-demo.raw.clicks (DT_CLICKS >= '2026-12-01'), which require a partition filter. Scans about 4.00 KiB") {
		t.Errorf("text %q", text)
	}
}

// The plan stops at maxPartitionFilters tables, naming the bound; the
// control at the bound succeeds.
func TestPreviewFilterBound(t *testing.T) {
	for _, n := range []int{maxPartitionFilters, maxPartitionFilters + 1} {
		var names []string
		for i := range n {
			names = append(names, fmt.Sprintf("t%d", i))
		}

		be := newPartitionedBackend(names...)

		plan, err := partitionedRunner(t, be).EstimatePreview(context.Background(), viewRef(1), bq.QueryRequest{Project: "p"}, nil)

		switch {
		case n == maxPartitionFilters && (err != nil || len(plan.Filters) != n):
			t.Errorf("%d tables: %+v, %v", n, plan, err)
		case n > maxPartitionFilters && (!errors.Is(err, ErrPreviewFilter) || !strings.Contains(err.Error(), "more than 4")):
			t.Errorf("%d tables: %v, want the bound named", n, err)
		}
	}
}

// Failures name the table and say why, as a preview filter problem: a
// view without the column, a filter the view does not pass down, a
// table without partitions.
func TestPreviewFilterFailures(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*partitionedBackend)
		want  string
	}{
		{"no column", func(b *partitionedBackend) { b.viewCols = []string{"id"} }, "the view does not have as a column"},
		{"filter ignored", func(b *partitionedBackend) { b.ignore = true }, "still requires a filter"},
		{"no partitions", func(b *partitionedBackend) { b.partitions["events"] = "" }, "has no partition with rows"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			be := newPartitionedBackend("events")
			tc.setup(be)

			s := wait(t, partitionedRunner(t, be).PreviewQuery(viewRef(1), bq.QueryRequest{Project: "p"}, time.Minute))
			if s.State != RunFailed || !errors.Is(s.Err, ErrPreviewFilter) || !strings.Contains(s.Err.Error(), tc.want) ||
				!strings.Contains(s.Err.Error(), "bqui-demo.raw.events") {
				t.Fatalf("state %v, err %v", s.State, s.Err)
			}

			if p := Explain(s.Err); p.Title != "The view's tables need a partition filter" || strings.HasPrefix(p.Detail, "app:") {
				t.Errorf("problem %+v", p)
			}
		})
	}
}

// Integer-range partitions filter on the integer; time partitions on
// their start, as strings GoogleSQL coerces to the column's type.
func TestPartitionStart(t *testing.T) {
	timeTable := &bigquery.Table{TimePartitioning: &bigquery.TimePartitioning{Type: "DAY"}}
	rangeTable := &bigquery.Table{RangePartitioning: &bigquery.RangePartitioning{Field: "n"}}

	cases := []struct {
		t    *bigquery.Table
		id   string
		want string
	}{
		{timeTable, "2026", "'2026-01-01'"},
		{timeTable, "202612", "'2026-12-01'"},
		{timeTable, "20261203", "'2026-12-03'"},
		{timeTable, "2026120315", "'2026-12-03 15:00:00'"},
		{rangeTable, "-100", "-100"},
		{rangeTable, "20261203", "20261203"},
		{timeTable, "2026-12", ""},
		{timeTable, "123", ""},
		{rangeTable, "1e3", ""},
		{&bigquery.Table{}, "20261203", ""},
	}

	for _, tc := range cases {
		got, err := partitionStart(tc.t, tc.id)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("partitionStart(%q) = %q, %v; want %q", tc.id, got, err, tc.want)
		}
	}
}

func TestRequiredPartitionFilter(t *testing.T) {
	ingest := &bq.QueryError{Message: "Cannot query over table 'p.d.logs' without a filter over column(s) " +
		"'_PARTITION_LOAD_TIME', '_PARTITIONDATE', '_PARTITIONTIME' that can be used for partition elimination"}

	ref, cols, ok := requiredPartitionFilter(ingest)
	if !ok || ref != (bq.TableRef{Project: "p", Dataset: "d", Table: "logs"}) ||
		strings.Join(cols, ",") != "_PARTITION_LOAD_TIME,_PARTITIONDATE,_PARTITIONTIME" {
		t.Errorf("ingestion time: %v %v %v", ref, cols, ok)
	}

	for _, err := range []error{nil, errors.New("Syntax error: Unexpected end of script")} {
		if _, _, ok := requiredPartitionFilter(err); ok {
			t.Errorf("%v matched", err)
		}
	}
}

// The partitions lookup quotes the table name as a string literal.
func TestLatestPartitionSQLQuotes(t *testing.T) {
	got := latestPartitionSQL(bq.TableRef{Project: "p", Dataset: "d", Table: `it's\x`})
	if !strings.Contains(got, "FROM `p.d.INFORMATION_SCHEMA.PARTITIONS` WHERE table_name = 'it\\'s\\\\x' AND") {
		t.Errorf("sql %s", got)
	}
}

// A read session of a table that requires a partition filter fails (live:
// "Cannot query over table … without a filter over column(s) …"): the
// preview of its wide rows falls back to tabledata.list. Control: another
// session error still fails the preview.
func TestTablePreviewFallsBackWithoutPartitionFilter(t *testing.T) {
	cases := []struct {
		err      error
		wantRows bool
	}{
		{errors.New("bqstorage: create session: rpc error: code = InvalidArgument desc = request failed: Query error: " +
			"Cannot query over table 'p.d.t' without a filter over column(s) 'dt' that can be used for partition elimination"), true},
		{errors.New("bqstorage: create session: rpc error: code = PermissionDenied"), false},
	}

	for _, tc := range cases {
		meta := &previewMeta{rows: 50, rowBytes: 64 << 10}
		open := func(context.Context, bq.TableRef) (StorageSession, error) { return nil, tc.err }

		rn := NewRunner(RunnerOptions{
			Backend: &FakeBackend{}, Metadata: meta, Storage: open, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		s := wait(t, rn.PreviewTable(previewRef, meta.table()))

		meta.mu.Lock()
		pages := len(meta.pages)
		meta.mu.Unlock()

		switch {
		case tc.wantRows && (s.Err != nil || s.State != RunDone || pages == 0):
			t.Errorf("partition filter error: state %v, err %v, %d tabledata pages", s.State, s.Err, pages)
		case !tc.wantRows && (s.State != RunFailed || pages != 0):
			t.Errorf("other error: state %v, %d tabledata pages; want it to fail", s.State, pages)
		}
	}
}
