package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/sidebar"
	"github.com/paulourio/bqui/internal/store"
)

func queryTree() store.Tree {
	return store.Tree{
		Dirs: []store.DirNode{{
			RelDir:  "reports",
			Name:    "reports",
			Queries: []store.Query{{Name: "monthly", Path: "reports/monthly.sql"}},
		}},
		Queries: []store.Query{
			{Name: "orders", Title: "Order totals", Path: "orders.sql"},
		},
	}
}

// Folders come before the root queries when the tree gives no order.
func TestQueryItemsFoldersThenQueries(t *testing.T) {
	items := QueryItems(queryTree())

	if len(items) != 2 {
		t.Fatalf("got %d items, want 2 (folder, root query)", len(items))
	}

	if items[0].Kind.Query != QueryFolder || items[0].Title != "reports" {
		t.Errorf("first item = %+v, want the reports folder", items[0])
	}

	if len(items[0].Children) != 1 || items[0].Children[0].Title != "monthly" {
		t.Errorf("folder children = %+v, want the monthly query", items[0].Children)
	}

	if items[1].Kind.Query != QuerySaved || items[1].Title != "Order totals" {
		t.Errorf("second item = %+v, want the Order totals query", items[1])
	}
}

// A bare term keeps a query's folder path, and a folder's name matches as its
// own name, so the same filter serves Queries as it serves the explorer.
func TestQueryItemsFilterKeepsPath(t *testing.T) {
	rows := sidebar.Build(QueryItems(queryTree()), sidebar.Parse("monthly"))

	var titles []string
	for _, r := range rows {
		titles = append(titles, r.Title)
	}

	want := []string{"reports", "monthly"}
	if len(titles) != len(want) || titles[0] != want[0] || titles[1] != want[1] {
		t.Errorf("rows = %v, want %v", titles, want)
	}
}
