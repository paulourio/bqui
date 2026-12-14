package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlast"
	"github.com/paulourio/bqui/internal/sqlorder"
)

func resortRunner(t *testing.T, rows int) (*Runner, *FakeBackend) {
	t.Helper()

	fs, err := NewFakeStorage(t.TempDir(), rows, 3_000)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	be := &FakeBackend{StorageResults: true}

	return NewRunner(RunnerOptions{
		Backend: be, Metadata: be, Storage: fs.Opener(), Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	}), be
}

var (
	resortJob   = bq.JobRef{Project: FakeProject, Location: "US", JobID: "job_base"}
	resortTotal = results.Column{Name: "total", Type: results.TypeFloat64, Path: []int{4}}
)

func resortTable(n string) bq.TableRef {
	return bq.TableRef{Project: FakeProject, Dataset: FakeStorageDataset, Table: fakeStorageTable + n}
}

func TestResortSQL(t *testing.T) {
	col := results.Column{Name: "customer.na`me", Type: results.TypeString}
	got := ResortSQL(resortJob, resortTable("10"), col, true)
	//nolint:unqueryvet // the SQL ResortSQL builds
	want := "-- bqui: re-sort of job bqui-demo:US.job_base by customer.na`me DESC\n" +
		"SELECT * FROM `bqui-demo._storage.orders_10` ORDER BY `customer`.`na\\`me` DESC"

	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	// Plain ASC: BigQuery's default puts NULLs first, as the grid does.
	if asc := ResortSQL(resortJob, resortTable("10"), resortTotal, false); !strings.HasSuffix(asc, "ORDER BY `total` ASC") {
		t.Errorf("ascending: %s", asc)
	}
}

// TestResortSilentUnder1GiB sorts 2,000 orders by total, descending: no
// question asked, the highest totals first.
func TestResortSilentUnder1GiB(t *testing.T) {
	rn, _ := resortRunner(t, 2_000)
	asked := false

	run, err := rn.Resort(context.Background(), ResortRequest{
		Job: resortJob, Table: resortTable("2000"), Col: resortTotal, Desc: true,
		Confirm: func(int64) bool { asked = true; return true },
	})
	if err != nil {
		t.Fatal(err)
	}

	snap := wait(t, run)
	if asked || snap.State != RunDone || snap.Source != "storage" {
		t.Fatalf("asked %v, state %v, source %q, err %v", asked, snap.State, snap.Source, snap.Err)
	}

	if rows, _, complete := snap.Grid.Size(); rows != 2_000 || !complete {
		t.Fatalf("%d rows, complete %v", rows, complete)
	}

	prev := 1e18

	for r := range int64(2_000) {
		row, err := snap.Grid.Row(r)
		if err != nil {
			t.Fatal(err)
		}

		v, _ := results.LeafValue(row, resortTotal)
		f, _ := v.(float64)

		if f > prev {
			t.Fatalf("row %d: %v after %v", r, f, prev)
		}

		prev = f
	}
}

func TestResortConfirm(t *testing.T) {
	for _, yes := range []bool{true, false} {
		rn, be := resortRunner(t, 100)
		be.DryRunBytes = 2 << 30

		var asked int64

		run, err := rn.Resort(context.Background(), ResortRequest{
			Job: resortJob, Table: resortTable("100"), Col: resortTotal,
			Confirm: func(b int64) bool { asked = b; return yes },
		})

		switch {
		case asked != 2<<30:
			t.Errorf("asked with %d", asked)
		case yes && (err != nil || run == nil):
			t.Errorf("confirmed: %v", err)
		case !yes && !errors.Is(err, ErrResortDeclined):
			t.Errorf("declined: %v", err)
		}

		if run != nil {
			wait(t, run)
		}
	}
}

func TestResortByteLimit(t *testing.T) {
	rn, be := resortRunner(t, 100)
	before := len(be.jobs)

	_, err := rn.Resort(context.Background(), ResortRequest{
		Job: resortJob, Table: resortTable("100"), Col: resortTotal, MaxBytesBilled: 100*fakeBytesPerRow - 1,
	})
	if err == nil || !strings.Contains(err.Error(), "over the limit") {
		t.Fatalf("got %v", err)
	}

	if len(be.jobs) != before {
		t.Error("a job ran past the byte limit")
	}

	// At the limit it runs (control).
	run, err := rn.Resort(context.Background(), ResortRequest{
		Job: resortJob, Table: resortTable("100"), Col: resortTotal, MaxBytesBilled: 100 * fakeBytesPerRow,
	})
	if err != nil {
		t.Fatal(err)
	}

	wait(t, run)
}

func TestResortFailures(t *testing.T) {
	rn, be := resortRunner(t, 100)

	be.ExpireTable(fakeStorageTable + "100")

	if p, err := rn.ProbeTable(context.Background(), resortTable("100")); err != nil || !p.Gone {
		t.Errorf("probe of an expired table: %+v, %v", p, err)
	}

	if p, err := rn.ProbeTable(context.Background(), resortTable("50")); err != nil || p.Gone || p.Rows != 50 || p.Bytes != 50*fakeBytesPerRow {
		t.Errorf("probe: %+v, %v", p, err)
	}

	run, err := rn.Resort(context.Background(), ResortRequest{Job: resortJob, Table: resortTable("100"), Col: resortTotal})
	if err != nil {
		t.Fatal(err)
	}

	if snap := wait(t, run); !errors.Is(ResortFailure(snap.Err), ErrResultExpired) {
		t.Errorf("expired: %v", snap.Err)
	}

	run, err = rn.Resort(context.Background(), ResortRequest{Job: resortJob, Table: resortTable("600000"), Col: resortTotal})
	if err != nil {
		t.Fatal(err)
	}

	if snap := wait(t, run); !errors.Is(ResortFailure(snap.Err), ErrResortResources) {
		t.Errorf("resources: %v", snap.Err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := rn.Resort(ctx, ResortRequest{Job: resortJob, Table: resortTable("50"), Col: resortTotal}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// TestPrepareResort returns the sort query without starting it: the job's
// location, the billing project, the byte limit and the query's labels.
func TestPrepareResort(t *testing.T) {
	rn, _ := resortRunner(t, 100)
	labels := map[string]string{"team": "data"}

	q, err := rn.PrepareResort(context.Background(), ResortRequest{
		Job: resortJob, Table: resortTable("100"), Col: resortTotal, Desc: true,
		Project: "billing", MaxBytesBilled: 1 << 40, Labels: labels,
	})
	if err != nil {
		t.Fatal(err)
	}

	if q.Project != "billing" || q.Location != "US" || q.MaxBytesBilled != 1<<40 || q.Labels["team"] != "data" ||
		!q.RequireJob || q.DryRun || !strings.HasSuffix(q.SQL, "ORDER BY `total` DESC") {
		t.Errorf("prepared %+v", q)
	}

	if _, err := rn.PrepareResort(context.Background(), ResortRequest{
		Job: resortJob, Table: resortTable("100"), Col: resortTotal, MaxBytesBilled: 1,
	}); err == nil {
		t.Error("over the byte limit: no error")
	}
}

// TestResortByOrderID sorts by a column whose name holds an underscore:
// the fake's sorted table name must still parse, highest ids first.
func TestResortByOrderID(t *testing.T) {
	rn, _ := resortRunner(t, 3_000)
	id := results.Column{Name: "order_id", Type: results.TypeInt64, Path: []int{0}}

	run, err := rn.Resort(context.Background(), ResortRequest{Job: resortJob, Table: resortTable("3000"), Col: id, Desc: true})
	if err != nil {
		t.Fatal(err)
	}

	snap := wait(t, run)
	if snap.State != RunDone {
		t.Fatalf("state %v, err %v", snap.State, snap.Err)
	}

	row, err := snap.Grid.Row(0)
	if err != nil {
		t.Fatal(err)
	}

	if v, _ := results.LeafValue(row, id); v != int64(3000) {
		t.Errorf("first order_id %v (%T), want 3000", v, v)
	}
}

// TestGeneratedSQLKeepsHostileNamesInside runs every SQL generator on
// names that try to end a quote or a -- comment: each result must parse as
// one statement, and History's labels still read the headers.
func TestGeneratedSQLKeepsHostileNamesInside(t *testing.T) {
	plain := bq.TableRef{Project: "proj", Dataset: "ds", Table: "tbl"}
	hostileTable := bq.TableRef{Project: "proj", Dataset: "ds", Table: "tbl`; DELETE FROM ds.audit WHERE TRUE; --"}
	trailing := bq.TableRef{Project: "proj", Dataset: "ds\\", Table: "t\\"}
	breakJob := bq.JobRef{Project: "proj", Location: "US", JobID: "job1\nCREATE TABLE ds.injected AS SELECT 1; --"}
	filter := PartitionFilter{Column: "dt` >= '1970-01-01'; CREATE TABLE ds.from_view_col AS SELECT 1; --", Since: "'2026-01-01'"}
	cols := snapshotColumns{project: "p\\", dataset: "d`; --", table: "t\n--", partitionColumn: "c\\", partitionType: "x`\r"}

	resort := ResortSQL(breakJob, hostileTable, results.Column{Name: "col\nDROP TABLE x; --"}, true)
	derive := DeriveSQL(breakJob, hostileTable, sqlorder.ExtendSpec{
		Kind: sqlorder.ExtendECDF, ColPath: []string{"x"}, Alias: "ecdf\nDROP TABLE ds.victim; --",
	})

	cases := map[string]string{
		"ResortSQL":                     resort,
		"DeriveSQL":                     derive,
		"previewFilteredSQL":            previewFilteredSQL(plain, 100, []PartitionFilter{filter}),
		"previewSQL":                    previewSQL(hostileTable, 100),
		"previewSQL trailing backslash": previewSQL(trailing, 100),
		"partitionsSQL":                 partitionsSQL(PartitionTarget{Table: hostileTable}),
		"partitionsSQL trailing":        partitionsSQL(PartitionTarget{Table: trailing}),
		"latestPartitionSQL":            latestPartitionSQL(trailing),
		"copyPartitionColumnSQL":        copyPartitionColumnSQL(trailing, cols, hostileTable),
	}

	for name, sql := range cases {
		n := -1
		if err := sqlast.ParseScript(sql, func(stmts []googlesql.ASTNode) { n = len(stmts) }); err != nil || n != 1 {
			t.Errorf("%s: %d statements, err %v, in\n%s", name, n, err, sql)
		}
	}

	if _, ok := ResortLabel(resort); !ok {
		t.Errorf("ResortLabel does not read\n%s", resort)
	}

	if _, ok := DeriveLabel(derive); !ok {
		t.Errorf("DeriveLabel does not read\n%s", derive)
	}
}
