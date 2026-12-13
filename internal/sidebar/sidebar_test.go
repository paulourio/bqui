package sidebar

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// fixture is the sidebar as the Queries and Explorer sources would build it:
// folders, the open query's Destination, Referenced and Temp tables, and the
// catalog.
func fixture() []Item[string] {
	return []Item[string]{
		{Key: "folders", Kind: "section", Title: "Folders", Unmatched: true, Children: []Item[string]{
			{Key: "q:reports", Kind: "folder", Title: "reports", Children: []Item[string]{
				{Key: "q:reports/daily.sql", Kind: "query", Title: "daily.sql", Detail: "SELECT day FROM sales.daily_orders"},
			}},
			{Key: "q:adhoc.sql", Kind: "query", Title: "adhoc.sql"},
		}},
		{Key: "current", Kind: "section", Title: "Current Query", Unmatched: true, Children: []Item[string]{
			{Key: "dst", Kind: "group", Title: "Destination Tables", Unmatched: true, Children: []Item[string]{
				{Key: "dst/proj", Kind: "project", Title: "proj", Project: "proj", Children: []Item[string]{
					{Key: "dst/proj/sales", Kind: "dataset", Title: "sales", Dataset: "sales", Children: []Item[string]{
						{Key: "dst/proj/sales/out_totals", Kind: "table", Title: "out_totals", Table: true},
					}},
				}},
			}},
			{Key: "ref", Kind: "group", Title: "Referenced Tables", Unmatched: true, Children: []Item[string]{
				{Key: "ref/proj", Kind: "project", Title: "proj", Project: "proj", Children: []Item[string]{
					{Key: "ref/proj/sales", Kind: "dataset", Title: "sales", Dataset: "sales", Children: []Item[string]{
						{Key: "ref/proj/sales/daily_orders", Kind: "table", Title: "daily_orders", Table: true},
					}},
				}},
			}},
		}},
		{Key: "explorer", Kind: "section", Title: "Explorer", Unmatched: true, Children: []Item[string]{
			{Key: "cat/proj", Kind: "project", Title: "proj", Project: "proj", Children: []Item[string]{
				{Key: "cat/proj/sales", Kind: "dataset", Title: "sales", Dataset: "sales", Children: []Item[string]{
					{Key: "cat/proj/sales/daily_orders", Kind: "table", Title: "daily_orders", Table: true},
					{Key: "cat/proj/sales/loading", Kind: "placeholder", Title: "Loading…", Unmatched: true},
				}},
				{Key: "cat/proj/staging", Kind: "dataset", Title: "staging", Dataset: "staging", Children: []Item[string]{
					{Key: "cat/proj/staging/orders", Kind: "table", Title: "orders", Table: true},
				}},
			}},
		}},
	}
}

// keys returns the row keys in order.
func keys(rows []Row[string]) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Key
	}

	return out
}

// depthKeys returns each row's key and depth as "key@depth".
func depthKeys(rows []Row[string]) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = fmt.Sprintf("%s@%d", r.Key, r.Depth)
	}

	return out
}

func check(t *testing.T, input string, got []Row[string], want []string) {
	t.Helper()

	if g := keys(got); !slices.Equal(g, want) {
		t.Fatalf("Build(%q)\n got  %v\n want %v", input, g, want)
	}
}

func TestEmptySearchShowsEverythingInOrder(t *testing.T) {
	got := Build(fixture(), Parse("", time.Time{}))

	want := []string{
		"folders@0", "q:reports@1", "q:reports/daily.sql@2", "q:adhoc.sql@1",
		"current@0", "dst@1", "dst/proj@2", "dst/proj/sales@3", "dst/proj/sales/out_totals@4",
		"ref@1", "ref/proj@2", "ref/proj/sales@3", "ref/proj/sales/daily_orders@4",
		"explorer@0", "cat/proj@1", "cat/proj/sales@2", "cat/proj/sales/daily_orders@3",
		"cat/proj/sales/loading@3", "cat/proj/staging@2", "cat/proj/staging/orders@3",
	}

	if g := depthKeys(got); !slices.Equal(g, want) {
		t.Fatalf("empty search\n got  %v\n want %v", g, want)
	}
}

func TestBareTermKeepsPathAndSubtree(t *testing.T) {
	// reports matches a folder name; its saved query shows as part of the
	// subtree, and nothing else does.
	check(t, "reports", Build(fixture(), Parse("reports", time.Time{})),
		[]string{"folders", "q:reports", "q:reports/daily.sql"})
}

func TestBareTermMatchesNameAndDetailInEverySection(t *testing.T) {
	// The query matches by its name, the catalog table by its name, and the
	// Destination and Referenced tables keep their groups and projects.
	check(t, "daily", Build(fixture(), Parse("daily", time.Time{})), []string{
		"folders", "q:reports", "q:reports/daily.sql",
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestDetailIsSearched(t *testing.T) {
	// "sales" appears only in the saved query's text, yet the query shows
	// with its folder. The catalog's sales dataset shows with its subtree.
	check(t, "sales", Build(fixture(), Parse("sales", time.Time{})), []string{
		"folders", "q:reports", "q:reports/daily.sql",
		"current", "dst", "dst/proj", "dst/proj/sales", "dst/proj/sales/out_totals",
		"ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
		"cat/proj/sales/loading",
	})
}

func TestSectionHeaderDoesNotMatch(t *testing.T) {
	// "folders" names a section, but its header is unmatched, so no row under
	// it is shown. The same holds for the Current Query header.
	check(t, "folders", Build(fixture(), Parse("folders", time.Time{})), nil)
	check(t, "current", Build(fixture(), Parse("current", time.Time{})), nil)
}

func TestQualifierHidesItemsWithoutThatField(t *testing.T) {
	// Folders and saved queries have no dataset, so ds: hides them. The
	// datasets' own rows and their tables show, with their project path.
	check(t, "ds:sales", Build(fixture(), Parse("ds:sales", time.Time{})), []string{
		"current", "dst", "dst/proj", "dst/proj/sales", "dst/proj/sales/out_totals",
		"ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
		"cat/proj/sales/loading",
	})
}

func TestTableQualifierMatchesOnlyTables(t *testing.T) {
	// tb:daily does not match the query named daily.sql, which is not a table.
	check(t, "tb:daily", Build(fixture(), Parse("tb:daily", time.Time{})), []string{
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestProjectQualifierAndTermsAll(t *testing.T) {
	// Every term must match. orders matches the catalog's staging table and
	// the daily_orders tables; p:proj holds for all of them.
	check(t, "p:proj tb:orders", Build(fixture(), Parse("p:proj tb:orders", time.Time{})), []string{
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
		"cat/proj/staging", "cat/proj/staging/orders",
	})

	check(t, "p:other", Build(fixture(), Parse("p:other", time.Time{})), nil)
}

func TestNegationDropsMatchingRows(t *testing.T) {
	// orders matches daily_orders and orders, but -daily drops the first.
	// The dataset staging shows only as the path to orders.
	check(t, "orders -daily", Build(fixture(), Parse("orders -daily", time.Time{})), []string{
		"explorer", "cat/proj", "cat/proj/staging", "cat/proj/staging/orders",
	})
}

func TestNegationHidesSubtree(t *testing.T) {
	// -staging hides the staging dataset and the orders table under it, even
	// though the table matches orders. daily_orders in sales still shows.
	check(t, "orders -staging", Build(fixture(), Parse("orders -staging", time.Time{})), []string{
		"folders", "q:reports", "q:reports/daily.sql",
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestTableQualifierWithDatasetNegation(t *testing.T) {
	// tb:orders -ds:staging: tables with orders in their name, except those in
	// a dataset with staging in its name.
	check(t, "tb:orders -ds:staging", Build(fixture(), Parse("tb:orders -ds:staging", time.Time{})), []string{
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestNegationOnlyStartsFromEverything(t *testing.T) {
	// -orders keeps every row that does not contain orders, and drops the
	// query whose text does, the table daily_orders, and orders itself. A
	// dataset whose name lacks orders stays, even when its tables are gone.
	check(t, "-orders", Build(fixture(), Parse("-orders", time.Time{})), []string{
		"folders", "q:reports", "q:adhoc.sql",
		"current", "dst", "dst/proj", "dst/proj/sales", "dst/proj/sales/out_totals",
		"ref", "ref/proj", "ref/proj/sales",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/loading", "cat/proj/staging",
	})
}

func TestPlaceholderNeverMatchesItsOwnText(t *testing.T) {
	// The loading row is shown under a matching dataset, and never by its
	// own text.
	check(t, "loading", Build(fixture(), Parse("loading", time.Time{})), nil)
}

func TestEmptyQueryKeepsUnmatchedRows(t *testing.T) {
	// An empty search shows the placeholder even though it never matches.
	got := Build(fixture(), Parse("  ", time.Time{}))
	if !slices.Contains(keys(got), "cat/proj/sales/loading") {
		t.Fatal("empty search dropped the placeholder")
	}
}

func TestBuildKeepsOrderOfSectionsWhileFiltering(t *testing.T) {
	// Sections keep the order they were given, whatever matches.
	got := keys(Build(fixture(), Parse("sales", time.Time{})))
	folders, current, explorer := slices.Index(got, "folders"), slices.Index(got, "current"), slices.Index(got, "explorer")

	if folders < 0 || folders >= current || current >= explorer {
		t.Fatalf("sections out of order: %v", got)
	}
}

func TestHelpDescribesGrammar(t *testing.T) {
	help := Help()
	for _, want := range []string{"p:", "ds:", "tb:", "l: or label:", "w:", "past:", "-word hides", "Not used here: j:, u:, q:"} {
		if !strings.Contains(help, want) {
			t.Errorf("sidebar help lacks %q:\n%s", want, help)
		}
	}
}

var gNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// grammarFixture has labeled datasets, a labeled saved query, and queries
// of different ages under a finance folder.
func grammarFixture() []Item[string] {
	prod := map[string]string{"env": "prod"}
	return []Item[string]{
		{Key: "folders", Title: "Folders", Unmatched: true, Children: []Item[string]{
			{Key: "q:finance", Title: "finance", Workbook: "finance", Children: []Item[string]{
				{Key: "q:finance/new.sql", Title: "new.sql", Workbook: "finance", Modified: gNow.Add(-time.Hour)},
				{Key: "q:finance/old.sql", Title: "old.sql", Workbook: "finance", Modified: gNow.Add(-2 * 24 * time.Hour)},
			}},
			{Key: "q:labeled.sql", Title: "labeled.sql", Labels: prod, Modified: gNow.Add(-10 * 24 * time.Hour)},
			{Key: "q:orders.sql", Title: "orders.sql"},
		}},
		{Key: "explorer", Title: "Explorer", Unmatched: true, Children: []Item[string]{
			{Key: "cat/proj", Title: "proj", Project: "proj", Children: []Item[string]{
				{Key: "cat/proj/sales", Title: "sales", Dataset: "sales", Labels: prod, Children: []Item[string]{
					{Key: "cat/proj/sales/orders", Title: "orders", Table: true},
				}},
				{Key: "cat/proj/staging", Title: "staging", Dataset: "staging", Children: []Item[string]{
					{Key: "cat/proj/staging/events", Title: "events", Table: true},
				}},
			}},
		}},
	}
}

func TestSidebarGrammarQualifiers(t *testing.T) {
	tests := []struct {
		query string
		want  []string
	}{
		// l: keeps labeled datasets (with their subtree) and labeled saved
		// queries, and drops unlabeled items.
		{"l:env=prod", []string{"folders", "q:labeled.sql", "explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/orders"}},
		{"-l:env=prod", []string{
			"folders", "q:finance", "q:finance/new.sql", "q:finance/old.sql", "q:orders.sql",
			"explorer", "cat/proj", "cat/proj/staging", "cat/proj/staging/events",
		}},
		{"w:finance", []string{"folders", "q:finance", "q:finance/new.sql", "q:finance/old.sql"}},
		// past: keeps recent queries; these catalog items have no times, and
		// a folder shows through its children only.
		{"past:1d", []string{"folders", "q:finance", "q:finance/new.sql"}},
		{"past:30d", []string{"folders", "q:finance", "q:finance/new.sql", "q:finance/old.sql", "q:labeled.sql"}},
		{"-between:3d-1d", []string{
			"folders", "q:finance", "q:finance/new.sql", "q:labeled.sql", "q:orders.sql",
			"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/orders", "cat/proj/staging", "cat/proj/staging/events",
		}},
	}
	for _, tc := range tests {
		check(t, tc.query, Build(grammarFixture(), Parse(tc.query, gNow)), tc.want)
	}
}

// windowFixture has a finance folder with queries of two ages and a
// dataset with times holding tables of two ages and a placeholder.
func windowFixture() []Item[string] {
	ago := func(d time.Duration) time.Time { return gNow.Add(-d) }
	return []Item[string]{
		{Key: "folders", Title: "Folders", Unmatched: true, Children: []Item[string]{
			{Key: "q:finance", Title: "finance", Workbook: "finance", Children: []Item[string]{
				{Key: "q:finance/new.sql", Title: "new.sql", Workbook: "finance", Modified: ago(time.Hour)},
				{Key: "q:finance/old.sql", Title: "old.sql", Workbook: "finance", Modified: ago(48 * time.Hour)},
				{Key: "q:finance/note", Title: "No more queries", Unmatched: true},
			}},
		}},
		{Key: "explorer", Title: "Explorer", Unmatched: true, Children: []Item[string]{
			{Key: "cat/proj", Title: "proj", Project: "proj", Children: []Item[string]{
				{
					Key: "cat/proj/recent", Title: "recent", Dataset: "recent",
					Created: ago(400 * 24 * time.Hour), Modified: ago(2 * time.Hour),
					Children: []Item[string]{
						{Key: "cat/proj/recent/t_new", Title: "t_new", Table: true, Created: ago(3 * time.Hour)},
						{Key: "cat/proj/recent/t_old", Title: "t_old", Table: true, Created: ago(40 * 24 * time.Hour)},
						{Key: "cat/proj/recent/loading", Title: "Loading…", Unmatched: true},
					},
				},
			}},
		}},
	}
}

// TestSidebarWindowsApplyPerItem checks that a window is not inherited: a
// text match passes down to a subtree, but each item there must be in the
// window on its own times.
func TestSidebarWindowsApplyPerItem(t *testing.T) {
	tests := []struct {
		query string
		want  []string
	}{
		// The folder matches by name and has no times; its recent query
		// shows, its older one doesn't, and the note stays.
		{"finance past:1d", []string{"folders", "q:finance", "q:finance/new.sql", "q:finance/note"}},
		// The dataset is in the window itself, and shows only its recent
		// table. Without a bare term, notes and placeholders don't pass a
		// window: they would show every empty or failed container.
		{"past:1d", []string{
			"folders", "q:finance", "q:finance/new.sql",
			"explorer", "cat/proj", "cat/proj/recent", "cat/proj/recent/t_new",
		}},
		{"ds:recent past:1d", []string{"explorer", "cat/proj", "cat/proj/recent", "cat/proj/recent/t_new"}},
		// A window no time fits shows nothing, placeholders included.
		{"past:1d between:30d-15d", nil},
		{"recent past:1d between:30d-15d", nil},
		// Nothing under the matching dataset is in the window, but its
		// placeholder is exempt and keeps the path: tables still loading
		// may fit.
		{"recent between:30d-1d", []string{"explorer", "cat/proj", "cat/proj/recent", "cat/proj/recent/loading"}},
		{"staging past:1d", nil},
		{"-between:3d-1d finance", []string{"folders", "q:finance", "q:finance/new.sql", "q:finance/note"}},
		// Controls without a window: a matching container shows its whole
		// subtree, as before.
		{"finance", []string{"folders", "q:finance", "q:finance/new.sql", "q:finance/old.sql", "q:finance/note"}},
		{"recent", []string{
			"explorer", "cat/proj", "cat/proj/recent",
			"cat/proj/recent/t_new", "cat/proj/recent/t_old", "cat/proj/recent/loading",
		}},
	}
	for _, tc := range tests {
		check(t, tc.query, Build(windowFixture(), Parse(tc.query, gNow)), tc.want)
	}
}

func TestSidebarIgnoresOtherKinds(t *testing.T) {
	want := keys(Build(grammarFixture(), Parse("orders", gNow)))
	if len(want) == 0 {
		t.Fatal("orders lists nothing")
	}

	for _, in := range []string{"j:x orders", "q:select orders", "state:done orders"} {
		check(t, in, Build(grammarFixture(), Parse(in, gNow)), want)
	}

	for in, note := range map[string]string{
		"j:x orders":   "j: doesn't apply to the sidebar",
		"q:select":     "q: doesn't apply to the sidebar",
		"orders":       "",
		"past:1d":      "",
		"u:a type:x q": "u: and type: don't apply to the sidebar",
	} {
		if got := Note(in); got != note {
			t.Errorf("Note(%q) = %q, want %q", in, got, note)
		}
	}
}
