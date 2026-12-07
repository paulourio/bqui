package app

import (
	"fmt"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/compose"
)

func TestSearchComposeTables(t *testing.T) {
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
		Ref:  catalog.TableRef{Project: "shop", Dataset: "sales", Table: "orders"},
		Type: "TABLE",
		Schema: []catalog.ColumnMeta{
			{Name: "order_id", Type: "INT64"},
			{Name: "zq_status_cd", Type: "STRING"},
			{Name: "customer", Type: "RECORD", Fields: []catalog.ColumnMeta{
				{Name: "loyalty_tier", Type: "STRING"},
			}},
		},
	})

	explorerTables := []ObjectInfo{
		{Kind: KindTable, Project: "shop", Dataset: "sales", Name: "orders", TableType: "TABLE"},
		{Kind: KindView, Project: "shop", Dataset: "analytics", Name: "order_summary_v", TableType: "VIEW"},
		{Kind: KindShardGroup, Project: "shop", Dataset: "events", Name: "events_", TableType: "TABLE", Shards: []string{"events_20261201"}},
		{Kind: KindDataset, Project: "shop", Dataset: "sales", Name: "sales"},
	}

	// Search matching both cached table and explorer-loaded view, deduplicating orders.
	hits := SearchComposeTables(t.Context(), st, explorerTables, "order")
	if len(hits) != 2 {
		t.Fatalf("hits = %+v, want 2", hits)
	}

	if hits[0].Ref != "shop.sales.orders" || len(hits[0].Columns) != 1 || hits[0].Columns[0] != "order_id" {
		t.Errorf("first hit = %+v", hits[0])
	}

	if hits[1].Ref != "shop.analytics.order_summary_v" || hits[1].Type != "VIEW" {
		t.Errorf("second hit = %+v", hits[1])
	}

	// Search by nested cached column name alone.
	colHits := SearchComposeTables(t.Context(), st, explorerTables, "loyalty_tier")
	if len(colHits) != 1 || colHits[0].Ref != "shop.sales.orders" || colHits[0].Columns[0] != "customer.loyalty_tier" {
		t.Errorf("column search hits = %+v", colHits)
	}

	// Cap at compose.MaxSearchTables (30).
	many := make([]ObjectInfo, 45)
	for i := range many {
		many[i] = ObjectInfo{Kind: KindTable, Project: "p", Dataset: "d", Name: fmt.Sprintf("item_%02d", i), TableType: "TABLE"}
	}

	capped := SearchComposeTables(t.Context(), nil, many, "item")
	if len(capped) != compose.MaxSearchTables {
		t.Errorf("capped len = %d, want %d", len(capped), compose.MaxSearchTables)
	}
}
