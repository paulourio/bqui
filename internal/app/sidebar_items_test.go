package app

import (
	"strings"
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

func collectQueryNotes(items []sidebar.Item[ItemKind]) []sidebar.Item[ItemKind] {
	var out []sidebar.Item[ItemKind]
	var walk func([]sidebar.Item[ItemKind])
	walk = func(list []sidebar.Item[ItemKind]) {
		for _, it := range list {
			if it.Kind.Source == SourceQueries && it.Kind.Query == QueryNote {
				out = append(out, it)
			}
			walk(it.Children)
		}
	}
	walk(items)
	return out
}

// TestQueryItemsShowEveryTruncation: every cut of the folder walk (root
// entries, skipped folders, the depth limit, a folder's entries) shows as
// a note item in the query list.
func TestQueryItemsShowEveryTruncation(t *testing.T) {
	tree := store.Tree{
		Root:          "/tmp/lib",
		RootTruncated: true,
		FolderLimit:   500,
		SkippedDirs:   17,
		EntryBudget:   10000,
		HitDepthLimit: true,
		MaxDepth:      12,
		Dirs: []store.DirNode{
			{
				Name:      "analytics",
				RelDir:    "analytics",
				Path:      "/tmp/lib/analytics",
				Truncated: true,
				Limit:     500,
				Queries: []store.Query{
					{Name: "q1.sql", Path: "/tmp/lib/analytics/q1.sql"},
				},
			},
		},
	}

	items := QueryItems(tree, nil)
	notes := collectQueryNotes(items)
	if len(notes) != 4 {
		t.Fatalf("got %d QueryNote items, want 4 (RootTruncated, SkippedDirs, HitDepthLimit, DirNode.Truncated): %+v", len(notes), notes)
	}

	for _, n := range notes {
		if !n.Unmatched {
			t.Errorf("QueryNote %q has Unmatched=false, want true", n.Key)
		}
		if !strings.HasPrefix(n.Key, "note:") {
			t.Errorf("QueryNote key = %q, want prefix \"note:\"", n.Key)
		}
		if n.Title == "" || n.Detail == "" {
			t.Errorf("QueryNote %q has empty Title/Detail: title=%q detail=%q", n.Key, n.Title, n.Detail)
		}
	}

	// Verify all four truncation notices are present in expected locations (3 top-level, 1 inside analytics).
	var topTitles, folderTitles []string
	for _, it := range items {
		if it.Kind.Source == SourceQueries && it.Kind.Query == QueryNote {
			topTitles = append(topTitles, it.Title)
		}
		if it.Key == "dir:analytics" {
			for _, ch := range it.Children {
				if ch.Kind.Source == SourceQueries && ch.Kind.Query == QueryNote {
					folderTitles = append(folderTitles, ch.Title)
				}
			}
		}
	}

	topJoined := strings.Join(topTitles, " | ")
	for _, want := range []string{"500 folders", "17 more folders are not listed", "deeper than 12 levels"} {
		if !strings.Contains(topJoined, want) {
			t.Errorf("top-level QueryNote titles %q missing %q", topJoined, want)
		}
	}
	if len(folderTitles) != 1 || !strings.Contains(folderTitles[0], "500 files") {
		t.Errorf("folder QueryNote titles = %v, want one mentioning \"500 files\"", folderTitles)
	}
}
