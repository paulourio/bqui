package app

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/search"
	"github.com/paulourio/bqui/internal/sidebar"
)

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

	items := ExplorerItems(tr, tr.Children, nil, RootID)

	queries := []string{
		"orders", "sales", "daily", "partitioned", "loading", "unavailable",
		"tb:orders", "tb:daily", "tb:clean", "tb:loading",
		"ds:sales", "ds:staging orders", "ds:sales tb:v_",
		"p:other", "p:proj tb:orders", "p:other ds:sales",
		"\"daily orders\"", "clean_orders",
		"churn", "other events", "zz",
	}

	for _, in := range queries {
		q := search.Parse(in, explorerGrammar)
		if q.Empty() {
			continue
		}

		vis := tr.textVisible(q, noLabels)

		want := []string{}
		for id := range vis {
			if id != RootID {
				want = append(want, strconv.FormatUint(id, 10))
			}
		}

		var got []string
		for _, r := range sidebar.Build(items, sidebar.Parse(in, time.Time{})) {
			got = append(got, strings.TrimPrefix(r.Key, "node:"))
		}

		slices.Sort(want)
		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("query %q\n sidebar  %v\n explorer %v", in, got, want)
		}
	}
}
