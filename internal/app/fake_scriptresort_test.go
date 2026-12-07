package app

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// A server sort of a script statement's result re-sorts that statement's
// own rows (its LIMIT), not the script's last result.
func TestFakeScriptStatementResort(t *testing.T) {
	f := &FakeBackend{}
	ctx := context.Background()
	sql := "CREATE TEMP TABLE a AS SELECT 1 AS x;\nSELECT order_id, total FROM orders LIMIT 40;\nSELECT 1 AS y LIMIT 3;\n"

	res, err := f.Query(ctx, bq.QueryRequest{SQL: sql})
	if err != nil {
		t.Fatal(err)
	}

	s, _ := LoadScript(ctx, f, *res.Job, true, 3)
	mid, _ := f.GetJob(ctx, s.Statements[1].Ref)
	dest := Destination(mid)

	if p, _ := f.GetTable(ctx, *dest); p == nil || p.NumRows != 40 {
		t.Fatalf("statement 2's table: %+v", p)
	}

	sorted, err := f.Query(ctx, bq.QueryRequest{SQL: ResortSQL(s.Statements[1].Ref, *dest, resortTotal, true)})
	if err != nil {
		t.Fatal(err)
	}

	page, err := f.ResultPage(ctx, *sorted.Job, "", 100)
	if err != nil || len(page.Rows) != 40 {
		t.Fatalf("sorted rows: %d, %v", len(page.Rows), err)
	}

	want, _ := FakeSortedOrders(40, "total", true)
	if got := page.Rows[0].F[0].V; got != itoaID(want[0]) {
		t.Errorf("first sorted order %v, want %s", got, itoaID(want[0]))
	}
}

func itoaID(id int) string { return fakeOrderRows(id, 1)[0].F[0].V.(string) }
