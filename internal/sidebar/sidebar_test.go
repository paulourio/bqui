package sidebar

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/search"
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
	got := Build(fixture(), Parse(""))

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
	check(t, "reports", Build(fixture(), Parse("reports")),
		[]string{"folders", "q:reports", "q:reports/daily.sql"})
}

func TestBareTermMatchesNameAndDetailInEverySection(t *testing.T) {
	// The query matches by its name, the catalog table by its name, and the
	// Destination and Referenced tables keep their groups and projects.
	check(t, "daily", Build(fixture(), Parse("daily")), []string{
		"folders", "q:reports", "q:reports/daily.sql",
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestDetailIsSearched(t *testing.T) {
	// "sales" appears only in the saved query's text, yet the query shows
	// with its folder. The catalog's sales dataset shows with its subtree.
	check(t, "sales", Build(fixture(), Parse("sales")), []string{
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
	check(t, "folders", Build(fixture(), Parse("folders")), nil)
	check(t, "current", Build(fixture(), Parse("current")), nil)
}

func TestQualifierHidesItemsWithoutThatField(t *testing.T) {
	// Folders and saved queries have no dataset, so ds: hides them. The
	// datasets' own rows and their tables show, with their project path.
	check(t, "ds:sales", Build(fixture(), Parse("ds:sales")), []string{
		"current", "dst", "dst/proj", "dst/proj/sales", "dst/proj/sales/out_totals",
		"ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
		"cat/proj/sales/loading",
	})
}

func TestTableQualifierMatchesOnlyTables(t *testing.T) {
	// tb:daily does not match the query named daily.sql, which is not a table.
	check(t, "tb:daily", Build(fixture(), Parse("tb:daily")), []string{
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestProjectQualifierAndTermsAll(t *testing.T) {
	// Every term must match. orders matches the catalog's staging table and
	// the daily_orders tables; p:proj holds for all of them.
	check(t, "p:proj tb:orders", Build(fixture(), Parse("p:proj tb:orders")), []string{
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
		"cat/proj/staging", "cat/proj/staging/orders",
	})

	check(t, "p:other", Build(fixture(), Parse("p:other")), nil)
}

func TestNegationDropsMatchingRows(t *testing.T) {
	// orders matches daily_orders and orders, but -daily drops the first.
	// The dataset staging shows only as the path to orders.
	check(t, "orders -daily", Build(fixture(), Parse("orders -daily")), []string{
		"explorer", "cat/proj", "cat/proj/staging", "cat/proj/staging/orders",
	})
}

func TestNegationHidesSubtree(t *testing.T) {
	// -staging hides the staging dataset and the orders table under it, even
	// though the table matches orders. daily_orders in sales still shows.
	check(t, "orders -staging", Build(fixture(), Parse("orders -staging")), []string{
		"folders", "q:reports", "q:reports/daily.sql",
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestTableQualifierWithDatasetNegation(t *testing.T) {
	// tb:orders -ds:staging: tables with orders in their name, except those in
	// a dataset with staging in its name.
	check(t, "tb:orders -ds:staging", Build(fixture(), Parse("tb:orders -ds:staging")), []string{
		"current", "ref", "ref/proj", "ref/proj/sales", "ref/proj/sales/daily_orders",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/daily_orders",
	})
}

func TestNegationOnlyStartsFromEverything(t *testing.T) {
	// -orders keeps every row that does not contain orders, and drops the
	// query whose text does, the table daily_orders, and orders itself. A
	// dataset whose name lacks orders stays, even when its tables are gone.
	check(t, "-orders", Build(fixture(), Parse("-orders")), []string{
		"folders", "q:reports", "q:adhoc.sql",
		"current", "dst", "dst/proj", "dst/proj/sales", "dst/proj/sales/out_totals",
		"ref", "ref/proj", "ref/proj/sales",
		"explorer", "cat/proj", "cat/proj/sales", "cat/proj/sales/loading", "cat/proj/staging",
	})
}

func TestPlaceholderNeverMatchesItsOwnText(t *testing.T) {
	// The loading row is shown under a matching dataset, and never by its
	// own text.
	check(t, "loading", Build(fixture(), Parse("loading")), nil)
}

func TestEmptyQueryKeepsUnmatchedRows(t *testing.T) {
	// An empty search shows the placeholder even though it never matches.
	got := Build(fixture(), Parse("  "))
	if !slices.Contains(keys(got), "cat/proj/sales/loading") {
		t.Fatal("empty search dropped the placeholder")
	}
}

func TestBuildKeepsOrderOfSectionsWhileFiltering(t *testing.T) {
	// Sections keep the order they were given, whatever matches.
	got := keys(Build(fixture(), Parse("sales")))
	folders, current, explorer := slices.Index(got, "folders"), slices.Index(got, "current"), slices.Index(got, "explorer")

	if folders < 0 || folders >= current || current >= explorer {
		t.Fatalf("sections out of order: %v", got)
	}
}

func TestHelpDescribesGrammar(t *testing.T) {
	if missing := search.Undocumented(Grammar); len(missing) > 0 {
		t.Errorf("undocumented sidebar prefixes: %v", missing)
	}

	help := Help()
	for _, want := range []string{"p:", "ds:", "tb:", "-word hides"} {
		if !strings.Contains(help, want) {
			t.Errorf("sidebar help lacks %q:\n%s", want, help)
		}
	}

	for _, absent := range []string{"past:", "job:", "w:"} {
		if strings.Contains(help, absent) {
			t.Errorf("sidebar help names %q, which the sidebar does not accept:\n%s", absent, help)
		}
	}
}
