package app

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlorder"
	"github.com/paulourio/bqui/internal/store"
)

func TestDeriveSQLAndLabel(t *testing.T) {
	t.Parallel()

	job := bq.JobRef{Project: "proj", Location: "US", JobID: "job_123"}
	tbl := bq.TableRef{Project: "proj", Dataset: "_anon", Table: "anon_123"}
	spec := sqlorder.ExtendSpec{
		Kind:       sqlorder.ExtendRollingMean,
		ColPath:    []string{"total"},
		Alias:      "avg_total",
		WindowSize: 4,
		OrderBy:    []sqlorder.OrderItem{sqlorder.OrderItemForPath([]string{"order_id"}, false)},
	}

	sql := DeriveSQL(job, tbl, spec)
	want := "-- bqui: add column avg_total to job proj:US.job_123\n" +
		"FROM `proj._anon.anon_123`\n" +
		"|> EXTEND AVG(total) OVER (ORDER BY order_id ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS avg_total\n" +
		"|> ORDER BY order_id"
	if sql != want {
		t.Fatalf("DeriveSQL:\n%s\nwant:\n%s", sql, want)
	}

	if !IsDerive(sql) {
		t.Error("IsDerive = false, want true")
	}

	if lbl, ok := DeriveLabel(sql); !ok || lbl != "Add avg_total to job_123" {
		t.Errorf("DeriveLabel = (%q, %v)", lbl, ok)
	}

	if lbl, ok := DeriveLabel("SELECT 1"); ok || lbl != "" {
		t.Errorf("DeriveLabel non-derive = (%q, %v)", lbl, ok)
	}

	// JobRow summary and LatestQueryRun integration.
	if got := (JobRow{SQL: sql}).Summary(); got != "Add avg_total to job_123" {
		t.Errorf("JobRow.Summary = %q", got)
	}

	deriveRun := store.Run{JobID: "drv1", SQL: sql}
	queryRun := store.Run{JobID: "q1", SQL: "SELECT * FROM orders"}

	if got, ok := LatestQueryRun([]store.Run{deriveRun, queryRun}); !ok || got.JobID != "q1" {
		t.Errorf("LatestQueryRun = (%+v, %v), want q1", got, ok)
	}
}

func TestDeriveEligibility(t *testing.T) {
	t.Parallel()

	dest := &bq.TableRef{Project: "p", Dataset: "d", Table: "t"}
	numCol := results.Column{Name: "total", Type: results.TypeFloat64}

	cases := []struct {
		name       string
		in         TierInput
		wantOK     bool
		wantReason string
	}{
		{
			name:   "valid at limit",
			in:     TierInput{Kind: RunKindQuery, Col: numCol, Dest: dest, DestKnown: true, DestRows: MaxServerSortRows},
			wantOK: true,
		},
		{
			name:       "over limit",
			in:         TierInput{Kind: RunKindQuery, Col: numCol, Dest: dest, DestKnown: true, DestRows: MaxServerSortRows + 1},
			wantReason: "10,000,000",
		},
		{
			name: "non-numeric",
			in:   TierInput{Kind: RunKindQuery, Col: results.Column{Name: "s", Type: results.TypeString}, Dest: dest},
		},
		{
			name: "repeated",
			in:   TierInput{Kind: RunKindQuery, Col: results.Column{Name: "x", Type: results.TypeInt64, Repeated: true}, Dest: dest},
		},
		{
			name:       "preview",
			in:         TierInput{Kind: RunKindPreview, Col: numCol, Dest: dest},
			wantReason: "query result",
		},
		{
			name:       "no table",
			in:         TierInput{Kind: RunKindQuery, Col: numCol},
			wantReason: "result table",
		},
		{
			name:       "expired",
			in:         TierInput{Kind: RunKindQuery, Col: numCol, Dest: dest, DestKnown: true, DestGone: true},
			wantReason: "expired",
		},
	}

	for _, c := range cases {
		ok, reason := DeriveEligibility(c.in)
		if ok != c.wantOK {
			t.Errorf("%s: ok = %v, want %v (reason=%q)", c.name, ok, c.wantOK, reason)
		}

		if c.wantReason != "" && !strings.Contains(reason, c.wantReason) {
			t.Errorf("%s: reason = %q, want substring %q", c.name, reason, c.wantReason)
		}
	}
}

func TestPrepareDerive(t *testing.T) {
	t.Parallel()

	be := &FakeBackend{StorageResults: true}
	rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	job := bq.JobRef{Project: FakeProject, Location: "US", JobID: "job_base"}
	tbl := bq.TableRef{Project: FakeProject, Dataset: FakeStorageDataset, Table: "orders_10"}
	spec := sqlorder.ExtendSpec{
		Kind:       sqlorder.ExtendRollingMean,
		ColPath:    []string{"total"},
		Alias:      "avg_total",
		WindowSize: 4,
		OrderBy:    []sqlorder.OrderItem{sqlorder.OrderItemForPath([]string{"order_id"}, false)},
	}

	q, err := rn.PrepareDerive(context.Background(), DeriveRequest{
		Job: job, Table: tbl, Spec: spec, Project: FakeProject,
	})
	if err != nil {
		t.Fatalf("PrepareDerive: %v", err)
	}

	if !q.RequireJob || q.Project != FakeProject || !strings.Contains(q.SQL, "avg_total") {
		t.Errorf("unexpected query request: %+v", q)
	}

	// Over MaxBytesBilled (10 rows * 100 = 1000 bytes).
	if _, err := rn.PrepareDerive(context.Background(), DeriveRequest{
		Job: job, Table: tbl, Spec: spec, Project: FakeProject, MaxBytesBilled: 500,
	}); err == nil || !strings.Contains(err.Error(), "over the limit") {
		t.Errorf("MaxBytesBilled err = %v", err)
	}

	// Confirmation threshold (>= 1 GiB).
	beHigh := &FakeBackend{StorageResults: true, DryRunBytes: ResortConfirmBytes}
	rnHigh := NewRunner(RunnerOptions{Backend: beHigh, Metadata: beHigh, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	if _, err := rnHigh.PrepareDerive(context.Background(), DeriveRequest{
		Job: job, Table: tbl, Spec: spec, Project: FakeProject, Confirm: func(int64) bool { return false },
	}); !errors.Is(err, ErrDeriveDeclined) {
		t.Errorf("decline err = %v, want ErrDeriveDeclined", err)
	}

	if _, err := rnHigh.PrepareDerive(context.Background(), DeriveRequest{
		Job: job, Table: tbl, Spec: spec, Project: FakeProject, Confirm: func(b int64) bool { return b == ResortConfirmBytes },
	}); err != nil {
		t.Errorf("accept err = %v", err)
	}

	// Expired table.
	be.ExpireTable("orders_10")

	if _, err := rn.PrepareDerive(context.Background(), DeriveRequest{
		Job: job, Table: tbl, Spec: spec, Project: FakeProject,
	}); !errors.Is(err, ErrResultExpired) {
		t.Errorf("expired err = %v, want ErrResultExpired", err)
	}
}

func TestFakeDeriveRESTAndStorageParity(t *testing.T) {
	t.Parallel()

	const n = 12_000

	be := &FakeBackend{StorageResults: true}
	fs, err := NewFakeStorage(t.TempDir(), n, 3000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })

	rnREST := NewRunner(RunnerOptions{Backend: be, Metadata: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	rnArrow := NewRunner(RunnerOptions{Backend: be, Metadata: be, Storage: fs.Opener(), Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	base := wait(t, rnArrow.Start(bq.QueryRequest{SQL: "SELECT * FROM orders_storage LIMIT 12000"}))
	if base.State != RunDone || base.ResultTable == nil {
		t.Fatalf("base: %+v", base)
	}

	// 1. Rolling Mean (window 4) ordered by order_id.
	specAvg := sqlorder.ExtendSpec{
		Kind:       sqlorder.ExtendRollingMean,
		ColPath:    []string{"total"},
		Alias:      "avg_total",
		WindowSize: 4,
		OrderBy:    []sqlorder.OrderItem{sqlorder.OrderItemForPath([]string{"order_id"}, false)},
	}

	qAvg, err := rnArrow.PrepareDerive(context.Background(), DeriveRequest{
		Job: *base.Job, Table: *base.ResultTable, Spec: specAvg, Project: FakeProject,
	})
	if err != nil {
		t.Fatal(err)
	}

	runREST := rnREST.Start(qAvg)
	snapREST := wait(t, runREST)
	if snapREST.State != RunDone || fetchAll(t, runREST) != n {
		t.Fatalf("REST derive: state=%v err=%v", snapREST.State, snapREST.Err)
	}

	runArrow := rnArrow.Start(qAvg)
	snapArrow := wait(t, runArrow)
	if snapArrow.State != RunDone || snapArrow.Source != "storage" {
		t.Fatalf("Arrow derive: state=%v source=%q err=%v", snapArrow.State, snapArrow.Source, snapArrow.Err)
	}

	// Verify schema appended avg_total at the end and values match on both paths.
	colsA := snapArrow.Grid.Columns()
	colsR := snapREST.Grid.Columns()
	if len(colsA) != len(colsR) || colsA[len(colsA)-1].Name != "avg_total" {
		t.Fatalf("cols mismatch: arrow=%v rest=%v", colsA, colsR)
	}

	avgCol := colsA[len(colsA)-1]

	// Row 3 has totals [0, 1.25, 2.50, 3.75] -> mean = 1.875.
	rA, _ := snapArrow.Grid.Row(3)
	rR, _ := snapREST.Grid.Row(3)
	vA, _ := results.LeafValue(rA, avgCol)
	vR, _ := results.LeafValue(rR, avgCol)
	if math.Abs(vA.(float64)-1.875) > 1e-9 || math.Abs(vR.(float64)-1.875) > 1e-9 {
		t.Errorf("row 3 avg_total arrow=%v rest=%v, want 1.875", vA, vR)
	}

	// 2. Chain Acc. Sum on top of the derived table, plus ECDF.
	specAcc := sqlorder.ExtendSpec{
		Kind:    sqlorder.ExtendAccSum,
		ColPath: []string{"avg_total"},
		Alias:   "acc_avg_total",
		OrderBy: []sqlorder.OrderItem{sqlorder.OrderItemForPath([]string{"order_id"}, false)},
	}

	qAcc, err := rnArrow.PrepareDerive(context.Background(), DeriveRequest{
		Job: *snapArrow.Job, Table: *snapArrow.ResultTable, Spec: specAcc, Project: FakeProject,
	})
	if err != nil {
		t.Fatal(err)
	}

	runChain := rnArrow.Start(qAcc)
	snapChain := wait(t, runChain)
	if snapChain.State != RunDone {
		t.Fatalf("chained derive: state=%v err=%v", snapChain.State, snapChain.Err)
	}

	colsC := snapChain.Grid.Columns()
	if colsC[len(colsC)-1].Name != "acc_avg_total" || colsC[len(colsC)-2].Name != "avg_total" {
		t.Fatalf("chained cols = %v", colsC)
	}

	// 3. ECDF on total.
	specECDF := sqlorder.ExtendSpec{
		Kind:    sqlorder.ExtendECDF,
		ColPath: []string{"total"},
		Alias:   "ecdf_total",
		OrderBy: []sqlorder.OrderItem{sqlorder.OrderItemForPath([]string{"total"}, false)},
	}

	qECDF, err := rnArrow.PrepareDerive(context.Background(), DeriveRequest{
		Job: *base.Job, Table: *base.ResultTable, Spec: specECDF, Project: FakeProject,
	})
	if err != nil {
		t.Fatal(err)
	}

	runECDF := rnArrow.Start(qECDF)
	snapECDF := wait(t, runECDF)
	if snapECDF.State != RunDone {
		t.Fatalf("ecdf derive: state=%v err=%v", snapECDF.State, snapECDF.Err)
	}

	colsE := snapECDF.Grid.Columns()
	ecdfCol := colsE[len(colsE)-1]
	if ecdfCol.Name != "ecdf_total" {
		t.Fatalf("ecdf col = %v", ecdfCol)
	}

	lastRow, _ := snapECDF.Grid.Row(n - 1)
	lastVal, _ := results.LeafValue(lastRow, ecdfCol)
	if math.Abs(lastVal.(float64)-1.0) > 1e-9 {
		t.Errorf("last ecdf = %v, want 1.0", lastVal)
	}
}
