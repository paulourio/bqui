package app

import (
	"testing"
	"time"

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
	items := QueryItems(queryTree(), nil)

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
	rows := sidebar.Build(QueryItems(queryTree(), nil), sidebar.Parse("monthly", time.Time{}))

	var titles []string
	for _, r := range rows {
		titles = append(titles, r.Title)
	}

	want := []string{"reports", "monthly"}
	if len(titles) != len(want) || titles[0] != want[0] || titles[1] != want[1] {
		t.Errorf("rows = %v, want %v", titles, want)
	}
}

// A group takes its role's key and never matches by its own title; its tables
// are its children and keep their names for the filter.
func TestCurrentQueryItems(t *testing.T) {
	var groups [3]TableTreeNode
	groups[0] = TableTreeNode{Key: "dst", Kind: KindSection, Title: "Destination (1)", Children: []TableTreeNode{
		{Key: "dst\x1fp", Kind: KindProject, Title: "p", Children: []TableTreeNode{
			{Key: "dst\x1fp\x1fd", Kind: KindDataset, Title: "d", Children: []TableTreeNode{
				{Key: "dst\x1fp\x1fd\x1ft", Kind: KindTable, Title: "orders", Detail: "table"},
			}},
		}},
	}}
	groups[1] = TableTreeNode{Key: "ref", Kind: KindSection, Title: "Referenced (0)"}
	groups[2] = TableTreeNode{Key: "tmp", Kind: KindSection, Title: "Temp Tables (0)"}

	items := CurrentQueryItems(groups)

	if len(items) != 3 || items[0].Key != CurrentQueryKey(0) || items[2].Key != CurrentQueryKey(2) {
		t.Fatalf("items = %+v, want one group per role with its role key", items)
	}

	if !items[0].Unmatched || items[0].Title != "Destination (1)" {
		t.Errorf("group = %+v, want an unmatched Destination (1) group", items[0])
	}

	table := items[0].Children[0].Children[0].Children[0]
	if !table.Table || table.Title != "orders" || table.Kind.Source != SourceCurrentQuery {
		t.Errorf("table = %+v, want a current-query table named orders", table)
	}

	rows := sidebar.Build(items, sidebar.Parse("orders", time.Time{}))
	if len(rows) != 4 || rows[0].Title != "Destination (1)" || rows[3].Title != "orders" {
		t.Errorf("filter rows = %+v, want Destination > p > d > orders", rows)
	}
}

// A draft joins its folder when the folder is listed, creates the folders it
// will need when not, and sits at the root without a folder.
func TestWithDraft(t *testing.T) {
	base := QueryItems(queryTree(), nil)

	in := WithDraft(base, "reports", "Copy of job_1", "/lib/reports/Copy of job_1.sql")
	if len(in) != 2 || len(in[0].Children) != 2 || in[0].Children[1].Kind.Query != QueryDraft {
		t.Errorf("draft in reports = %+v, want it after monthly", in)
	}

	if len(base[0].Children) != 1 {
		t.Errorf("WithDraft changed its input: reports has %d children", len(base[0].Children))
	}

	nested := WithDraft(base, "new/deeper", "d", "/lib/new/deeper/d.sql")
	last := nested[len(nested)-1]
	if last.Key != "dir:new" || last.Kind.Query != QueryDraftFolder ||
		last.Children[0].Key != "dir:new/deeper" || last.Children[0].Children[0].Key != "query:/lib/new/deeper/d.sql" {
		t.Errorf("nested draft folders = %+v, want new > new/deeper > d", last)
	}

	root := WithDraft(base, "", "d", "/lib/d.sql")
	if got := root[len(root)-1]; got.Kind.Query != QueryDraft || got.Key != "query:/lib/d.sql" {
		t.Errorf("root draft = %+v, want a draft row at the root", got)
	}
}
