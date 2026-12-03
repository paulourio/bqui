package app

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// rawPageIDs reads every order_id of a fake job's results over REST,
// page by page, following the tokens.
func rawPageIDs(t *testing.T, be *FakeBackend, job bq.JobRef, pageRows int64) (ids, firsts []string) {
	t.Helper()

	token := ""

	for range 100 { // more pages than any test reads
		pg, err := be.ResultPageRaw(context.Background(), job, token, pageRows)
		if err != nil {
			t.Fatal(err)
		}

		rows, err := bq.NewRowDecoder(FakeOrdersSchema().Fields).Decode(pg.Rows)
		if err != nil {
			t.Fatal(err)
		}

		for i, r := range rows {
			id := fmt.Sprint(r[0])
			if i == 0 {
				firsts = append(firsts, id)
			}

			ids = append(ids, id)
		}

		if token = pg.PageToken; token == "" {
			return ids, firsts
		}
	}

	t.Fatal("too many pages")

	return nil, nil
}

// TestFakeResortPagesREST pages a fake server sort over REST: the rows
// come sorted, as BigQuery's sorted result table would send them.
func TestFakeResortPagesREST(t *testing.T) {
	be := &FakeBackend{StorageResults: true}
	ctx := context.Background()

	base, err := be.Query(ctx, bq.QueryRequest{SQL: "SELECT order_id, total FROM orders_storage LIMIT 2500"})
	if err != nil {
		t.Fatal(err)
	}

	if base.Destination == nil || base.Destination.Table != fakeStorageTable+"2500" {
		t.Fatalf("destination = %+v", base.Destination)
	}

	// Control: the query's own pages are ascending.
	if _, firsts := rawPageIDs(t, be, *base.Job, 1000); len(firsts) != 3 || firsts[0] != "1" || firsts[1] != "1001" {
		t.Fatalf("plain pages start at %v", firsts)
	}

	id := results.Column{Name: "order_id", Type: results.TypeInt64, Path: []int{0}}

	res, err := be.Query(ctx, bq.QueryRequest{SQL: ResortSQL(*base.Job, *base.Destination, id, true), SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	if !res.RowsSkipped || res.TotalRows != 2500 {
		t.Fatalf("resort: skipped %v, total %d", res.RowsSkipped, res.TotalRows)
	}

	ids, firsts := rawPageIDs(t, be, *res.Job, 1000)
	if len(ids) != 2500 || firsts[0] != "2500" || firsts[1] != "1500" || ids[len(ids)-1] != "1" {
		t.Fatalf("by order_id desc: %d rows, pages start at %v, last %s", len(ids), firsts, ids[len(ids)-1])
	}

	// By total ascending: the fake's own stable order.
	res, err = be.Query(ctx, bq.QueryRequest{SQL: ResortSQL(*base.Job, *base.Destination, resortTotal, false), SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	want, _ := FakeSortedOrders(2500, "total", false)

	ids, _ = rawPageIDs(t, be, *res.Job, 700)
	if len(ids) != len(want) {
		t.Fatalf("by total: %d rows", len(ids))
	}

	for i, w := range want {
		if ids[i] != strconv.Itoa(w+1) {
			t.Fatalf("by total: row %d is order %s, want %d", i, ids[i], w+1)
		}
	}

	// The generic page holds the same rows.
	pg, err := be.ResultPage(ctx, *res.Job, "", 3)
	if err != nil {
		t.Fatal(err)
	}

	for i, r := range pg.Rows {
		if r.F[0].V != strconv.Itoa(want[i]+1) {
			t.Errorf("generic page row %d = %v, want %d", i, r.F[0].V, want[i]+1)
		}
	}
}

// TestFakeResortSkipJobRows: like jobs.query, a sort job sends its first
// page of sorted rows inline unless the caller skips job rows, and the
// next page follows on in the same order.
func TestFakeResortSkipJobRows(t *testing.T) {
	be := &FakeBackend{StorageResults: true}
	ctx := context.Background()

	base, err := be.Query(ctx, bq.QueryRequest{SQL: "SELECT order_id, total FROM orders_storage LIMIT 2500"})
	if err != nil {
		t.Fatal(err)
	}

	id := results.Column{Name: "order_id", Type: results.TypeInt64, Path: []int{0}}
	sql := ResortSQL(*base.Job, *base.Destination, id, true)

	inline, err := be.Query(ctx, bq.QueryRequest{SQL: sql})
	if err != nil {
		t.Fatal(err)
	}

	rows, err := bq.NewRowDecoder(FakeOrdersSchema().Fields).Decode(inline.RawRows)
	if err != nil {
		t.Fatal(err)
	}

	if inline.RowsSkipped || len(rows) != fakeFirstPage || fmt.Sprint(rows[0][0]) != "2500" ||
		fmt.Sprint(rows[len(rows)-1][0]) != "1501" || inline.PageToken != "1000/2500" {
		t.Fatalf("inline: skipped %v, %d rows, token %q", inline.RowsSkipped, len(rows), inline.PageToken)
	}

	pg, err := be.ResultPageRaw(ctx, *inline.Job, inline.PageToken, 1000)
	if err != nil {
		t.Fatal(err)
	}

	next, err := bq.NewRowDecoder(FakeOrdersSchema().Fields).Decode(pg.Rows)
	if err != nil || len(next) == 0 || fmt.Sprint(next[0][0]) != "1500" {
		t.Fatalf("the page after the inline one: %d rows, %v", len(next), err)
	}

	skipped, err := be.Query(ctx, bq.QueryRequest{SQL: sql, SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	if !skipped.RowsSkipped || len(skipped.RawRows) != 0 || skipped.PageToken != "" || skipped.TotalRows != 2500 {
		t.Fatalf("skipped: %v, %d bytes, token %q, total %d",
			skipped.RowsSkipped, len(skipped.RawRows), skipped.PageToken, skipped.TotalRows)
	}
}

// TestResortWithoutStorage sorts on the server with a runner that has
// no Storage Read opener, as the smoke app does: the sort job pages its
// sorted rows over REST, the windows after the first included.
func TestResortWithoutStorage(t *testing.T) {
	const n = 25_000 // over DefaultFetchWindow, so FetchMore pages too

	be := &FakeBackend{StorageResults: true}
	rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	base := rn.Start(bq.QueryRequest{SQL: fmt.Sprintf("SELECT order_id, total FROM orders_storage LIMIT %d", n)})

	snap := wait(t, base)
	if snap.State != RunDone || snap.ResultTable == nil || snap.Source != "rest" {
		t.Fatalf("base: state %v, table %v, source %q, err %v", snap.State, snap.ResultTable, snap.Source, snap.Err)
	}

	probe, err := rn.ProbeTable(context.Background(), *snap.ResultTable)
	if err != nil || probe.Rows != n {
		t.Fatalf("probe = %+v, %v", probe, err)
	}

	id := results.Column{Name: "order_id", Type: results.TypeInt64, Path: []int{0}}

	run, err := rn.Resort(context.Background(), ResortRequest{
		Job: *snap.Job, Table: *snap.ResultTable, Col: id, Desc: true, Project: FakeProject,
	})
	if err != nil {
		t.Fatal(err)
	}

	if s := wait(t, run); s.State != RunDone {
		t.Fatalf("sort: state %v, err %v", s.State, s.Err)
	}

	if got := fetchAll(t, run); got != n {
		t.Fatalf("sort rows = %d", got)
	}

	g := run.Snapshot().Grid
	for i, want := range map[int64]int64{0: n, 1: n - 1, DefaultFetchWindow: n - DefaultFetchWindow, n - 1: 1} {
		row, err := g.Row(i)
		if err != nil {
			t.Fatal(err)
		}

		if v, _ := results.LeafValue(row, id); v != want {
			t.Errorf("row %d: order_id %v, want %d", i, v, want)
		}
	}
}

// TestFakeSetStorageResults switches result tables on and off. Under
// -race it also reads the switch from several goroutines while it
// changes (selectResult, the read queries make after f.mu is released):
// an unlocked read reports a race.
func TestFakeSetStorageResults(t *testing.T) {
	be := &FakeBackend{}
	ctx := context.Background()

	dest := func(sql string) *bq.TableRef {
		res, err := be.Query(ctx, bq.QueryRequest{SQL: sql})
		if err != nil {
			t.Fatal(err)
		}

		return res.Destination
	}

	if d := dest("SELECT order_id FROM orders_storage LIMIT 10"); d != nil {
		t.Errorf("off: destination %+v", d)
	}

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			for range 50 {
				if i%2 == 0 {
					be.SetStorageResults(i%4 == 0)
				} else {
					be.selectResult(&bq.QueryResult{}, "SELECT order_id FROM orders_storage LIMIT 10")
				}
			}
		})
	}

	wg.Wait()
	be.SetStorageResults(true)

	if d := dest("SELECT order_id FROM orders_storage LIMIT 10"); d == nil || d.Table != fakeStorageTable+"10" {
		t.Errorf("on: destination %+v", d)
	}

	// Control: a query over orders never gets a table.
	if d := dest("SELECT order_id FROM orders LIMIT 10"); d != nil {
		t.Errorf("orders: destination %+v", d)
	}

	be.SetStorageResults(false)

	if d := dest("SELECT order_id FROM orders_storage LIMIT 10"); d != nil {
		t.Errorf("off again: destination %+v", d)
	}
}
