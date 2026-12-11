package app

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
)

func TestCatalogColumnTypes(t *testing.T) {
	t.Parallel()

	opts := bqconfig.DefaultLSPOptions()
	opts.BigQueryAPIEnabled = false
	opts.CacheDir = t.TempDir()

	st, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	st.PutTable(&catalog.TableMeta{
		Ref: catalog.TableRef{Project: "shop", Dataset: "sales", Table: "events"},
		Schema: []catalog.ColumnMeta{
			{Name: "event_date", Type: "DATE"},
			{Name: "created_at", Type: "TIMESTAMP"},
			{Name: "s", Type: "RECORD", Fields: []catalog.ColumnMeta{{Name: "when", Type: "DATETIME"}}},
		},
	})

	c := NewCatalogColumnTypes(st)
	types := c.Lookup()

	for col, want := range map[string]string{"event_date": "DATE", "created_at": "TIMESTAMP", "s.when": "DATETIME", "nope": ""} {
		if got := types("shop.sales.events", col); got != want {
			t.Errorf("type of %s = %q; want %q", col, got, want)
		}
	}

	for range 2 {
		if got := types("shop.sales.other", "x"); got != "" {
			t.Errorf("unknown table typed %q", got)
		}
	}

	types("shop.sales.ga_sessions_*", "x")
	types("a.b", "x")

	if m := c.Missing(); len(m) != 1 || m[0].FullName() != "shop.sales.other" {
		t.Errorf("Missing = %v; want shop.sales.other once", m)
	}

	for _, n := range []int{MaxTypeTables, MaxTypeTables + 1} {
		many := NewCatalogColumnTypes(st)
		for i := range n {
			many.Lookup()("p.d.t"+strconv.Itoa(i), "x")
		}

		if got, want := len(many.Missing()), min(n, MaxTypeTables); got != want {
			t.Errorf("%d unknown tables: %d missing; want %d", n, got, want)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	if c.WaitMissing(ctx) {
		t.Error("WaitMissing found a table nothing fetches")
	}

	if d := time.Since(start); d > time.Second {
		t.Errorf("WaitMissing took %v with nothing pending", d)
	}

	if NewCatalogColumnTypes(nil).Lookup() != nil {
		t.Error("nil store: Lookup not nil")
	}
}
