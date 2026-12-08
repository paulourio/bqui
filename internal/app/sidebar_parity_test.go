package app

import (
	"slices"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/search"
	"github.com/paulourio/bqui/internal/sidebar"
)

// catalogItems converts the explorer tree under id into sidebar items, the way
// the sidebar will feed the catalog in.
func catalogItems(tr *Tree, id uint64) []sidebar.Item[NodeKind] {
	var out []sidebar.Item[NodeKind]

	for _, c := range tr.Children(id) {
		n, _ := tr.Node(c)

		it := sidebar.Item[NodeKind]{
			Key:       strconv.FormatUint(c, 10),
			Kind:      n.Kind,
			Title:     n.Title,
			Detail:    n.Detail,
			Table:     isTable(n.Kind),
			Unmatched: n.Kind == KindPlaceholder,
			Children:  catalogItems(tr, c),
		}

		switch n.Kind {
		case KindProject:
			it.Project = n.Title
		case KindDataset:
			it.Dataset = n.Title
		case KindRoot, KindSection, KindTable, KindView, KindMaterializedView,
			KindExternalTable, KindSnapshot, KindRoutine, KindModel,
			KindPlaceholder, KindShardGroup:
		}

		out = append(out, it)
	}

	return out
}

// TestSidebarFilterMatchesExplorerFilter is the parity control: for queries
// without negated terms, the sidebar's Build shows exactly the nodes the
// explorer's textVisible shows. Negated terms are left out on purpose. The
// sidebar hides a negated match with its subtree, and the explorer does not
// yet; phase 2 moves the explorer onto the sidebar's rule.
func TestSidebarFilterMatchesExplorerFilter(t *testing.T) {
	tr := NewTree()
	p := tr.Add(RootID, KindProject, "proj", "")
	ds := tr.Add(p, KindDataset, "sales", "")
	tr.Add(ds, KindTable, "daily_orders", "partitioned by day")
	tr.Add(ds, KindView, "v_orders", "")
	tr.Add(ds, KindPlaceholder, "Loading…", "")
	stg := tr.Add(p, KindDataset, "staging", "")
	tr.Add(stg, KindTable, "orders", "")
	tr.Add(stg, KindRoutine, "clean_orders", "")
	tr.Add(stg, KindModel, "churn", "")
	o := tr.Add(RootID, KindProject, "other", "")
	od := tr.Add(o, KindDataset, "sales", "")
	tr.Add(od, KindTable, "events", "")
	tr.Add(od, KindSnapshot, "orders_snap", "")
	tr.Add(RootID, KindPlaceholder, "Unavailable", "")

	items := catalogItems(tr, RootID)

	queries := []string{
		"orders", "sales", "daily", "partitioned", "loading", "unavailable",
		"tb:orders", "tb:daily", "tb:clean", "tb:loading",
		"ds:sales", "ds:staging orders", "ds:sales tb:v_",
		"pj:other", "pj:proj tb:orders", "pj:other ds:sales",
		"\"daily orders\"", "clean_orders",
		"churn", "other events", "zz",
	}

	for _, in := range queries {
		q := search.Parse(in, explorerGrammar)
		if q.Empty() {
			continue
		}

		vis := tr.textVisible(q)

		want := []string{}
		for id := range vis {
			if id != RootID {
				want = append(want, strconv.FormatUint(id, 10))
			}
		}

		var got []string
		for _, r := range sidebar.Build(items, sidebar.Parse(in)) {
			got = append(got, r.Key)
		}

		slices.Sort(want)
		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("query %q\n sidebar  %v\n explorer %v", in, got, want)
		}
	}
}
