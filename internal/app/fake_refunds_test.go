package app

import (
	"context"
	"encoding/json"
	"testing"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// TestFakeRefunds: a query naming refunds has every silver order's total
// negative, on its first page and on the pages after it, generic or raw;
// another query has none.
func TestFakeRefunds(t *testing.T) {
	ctx := context.Background()
	be := &FakeBackend{}

	signs := func(rows []*bigquery.TableRow) (neg, silverPos int) {
		for _, r := range rows {
			tier, _ := r.F[2].V.(map[string]any)["f"].([]any)[1].(map[string]any)["v"].(string)
			total, _ := r.F[4].V.(string)

			switch {
			case total != "" && total[0] == '-':
				neg++

				if tier != "silver" {
					t.Fatalf("negative total %s for tier %q", total, tier)
				}
			case tier == "silver" && total != "0":
				silverPos++
			}
		}

		return neg, silverPos
	}

	for _, c := range []struct {
		sql     string
		refunds bool
	}{
		{"SELECT * FROM refunds LIMIT 1500", true},
		{"SELECT * FROM orders LIMIT 1500", false}, // the control
	} {
		res, err := be.Query(ctx, bq.QueryRequest{SQL: c.sql})
		if err != nil {
			t.Fatal(err)
		}

		page, err := be.ResultPage(ctx, *res.Job, res.PageToken, 1000)
		if err != nil {
			t.Fatal(err)
		}

		raw, err := be.ResultPageRaw(ctx, *res.Job, res.PageToken, 1000)
		if err != nil {
			t.Fatal(err)
		}

		// The first page and the raw pages are REST JSON.
		var first, rawPage []*bigquery.TableRow
		if err := json.Unmarshal(res.RawRows, &first); err != nil {
			t.Fatal(err)
		}

		if err := json.Unmarshal(raw.Rows, &rawPage); err != nil {
			t.Fatal(err)
		}

		for i, rows := range [][]*bigquery.TableRow{first, page.Rows, rawPage} {
			neg, pos := signs(rows)
			if c.refunds && (neg == 0 || pos != 0) || !c.refunds && neg != 0 {
				t.Fatalf("%q page %d: %d negative totals, %d positive silver ones", c.sql, i, neg, pos)
			}
		}
	}
}
