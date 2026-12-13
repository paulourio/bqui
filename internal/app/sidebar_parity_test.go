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
// yet; phase 2 moves the explorer onto the sidebar's rule. Some nodes carry
// times, so windows are compared too.
func TestSidebarFilterMatchesExplorerFilter(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	const day = 24 * time.Hour
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	tr := NewTree()
	info := make(map[uint64]ObjectInfo)
	add := func(parent uint64, kind NodeKind, title, detail string, created, modified time.Time) uint64 {
		id := tr.Add(parent, kind, title, detail)
		info[id] = ObjectInfo{ID: id, Kind: kind, Created: created, Modified: modified}

		return id
	}
	var none time.Time
	p := add(RootID, KindProject, "proj", "", none, none)
	ds := add(p, KindDataset, "sales", "", ago(400*day), ago(2*time.Hour))
	add(ds, KindTable, "daily_orders", "partitioned by day", ago(3*time.Hour), none)
	add(ds, KindView, "v_orders", "", ago(20*day), none)
	add(ds, KindPlaceholder, "Loading…", "", none, none)
	stg := add(p, KindDataset, "staging", "", none, none)
	add(stg, KindTable, "orders", "", ago(40*day), ago(20*day))
	add(stg, KindRoutine, "clean_orders", "", ago(5*day), ago(time.Hour))
	add(stg, KindModel, "churn", "", none, none)
	o := add(RootID, KindProject, "other", "", none, none)
	od := add(o, KindDataset, "sales", "", none, none)
	add(od, KindTable, "events", "", ago(16*day), none)
	add(od, KindSnapshot, "orders_snap", "", none, none)
	add(RootID, KindPlaceholder, "Unavailable", "", none, none)

	lookup := func(id uint64) (ObjectInfo, bool) {
		o, ok := info[id]

		return o, ok
	}
	items := ExplorerItems(tr, tr.Children, lookup, RootID)

	queries := []string{
		"orders", "sales", "daily", "partitioned", "loading", "unavailable",
		"tb:orders", "tb:daily", "tb:clean", "tb:loading",
		"ds:sales", "ds:staging orders", "ds:sales tb:v_",
		"p:other", "p:proj tb:orders", "p:other ds:sales",
		"\"daily orders\"", "clean_orders",
		"churn", "other events", "zz",
		"past:1d", "between:30d-15d", "past:7d ds:sales", "orders past:1d",
		"staging past:1d", "sales past:1d", "between:1d-1d", "past:1d between:30d-15d", "sales past:1d between:30d-15d", "ds:sales past:1d",
	}

	for _, in := range queries {
		q := search.Parse(in, explorerGrammar).At(now)
		if q.Empty() {
			continue
		}

		vis := tr.textVisible(q, func(id uint64) ObjectInfo { return info[id] })

		want := []string{}
		for id := range vis {
			if id != RootID {
				want = append(want, strconv.FormatUint(id, 10))
			}
		}

		var got []string
		for _, r := range sidebar.Build(items, sidebar.Parse(in, now)) {
			got = append(got, strings.TrimPrefix(r.Key, "node:"))
		}

		slices.Sort(want)
		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("query %q\n sidebar  %v\n explorer %v", in, got, want)
		}
	}
}
