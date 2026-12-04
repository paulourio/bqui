//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// queryPane shows a run of sql (columns v FLOAT64, s STRING) and waits for
// its own order to be read.
func queryPane(t *testing.T, sql string) *ResultsPane {
	t.Helper()

	run := valueRunSQL(t, sql, 4)

	var p *ResultsPane

	onMain(t, func() {
		var win objc.ID

		p, win = styledPane(run, app.NewColumnStyles(nil, nil, nil))
		t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })
	})

	// The analysis is off the main thread; a few turns settle it.
	for range 20 {
		onMain(t, func() {})
	}

	pumpUntil(t, func() bool { return len(p.sort.query) > 0 })

	return p
}

// TestResultsQueryOrder: the query's ORDER BY shows on the titles, the
// first key primary; a click on that column turns it around, and the
// server's order shows the query's arrows again.
func TestResultsQueryOrder(t *testing.T) {
	p := queryPane(t, "SELECT v, s FROM t ORDER BY s DESC, v")

	onMain(t, func() {
		if p.SortIndicator(1) != appkit.SortDescending || p.SortIndicator(0) != appkit.SortAscending {
			t.Errorf("query arrows v %d s %d", p.SortIndicator(0), p.SortIndicator(1))
		}

		if _, primary := p.queryIndicators(); primary != columnID(1) {
			t.Errorf("primary %q", primary)
		}

		p.ClickColumnTitle(1) // s, ▼ in the query: ▲
	})

	shown := func(want results.SortKey) func() bool {
		return func() bool { k, w := p.SortState(); return k == want && !w }
	}

	if !pumpUntil(t, shown(results.SortBy(1, false))) {
		t.Fatal("a click on the query's primary column did not sort it ▲")
	}

	onMain(t, func() {
		if p.SortIndicator(1) != appkit.SortAscending || p.SortIndicator(0) != appkit.SortNone {
			t.Errorf("after the click: v %d s %d", p.SortIndicator(0), p.SortIndicator(1))
		}

		p.requestSort(results.ServerOrder)

		if p.SortIndicator(1) != appkit.SortDescending || p.SortIndicator(0) != appkit.SortAscending {
			t.Errorf("server order: v %d s %d", p.SortIndicator(0), p.SortIndicator(1))
		}
	})
}

// TestResultsQueryOrderKeys maps ordinals and stops at expressions; a
// script with control flow and a query without ORDER BY show nothing.
func TestResultsQueryOrderKeys(t *testing.T) {
	cases := map[string][]queryKey{
		"SELECT v, s FROM t ORDER BY 2":                   {{col: 1}},
		"SELECT v, s FROM t ORDER BY V DESC":              {{col: 0, desc: true}}, // case-insensitive
		"SELECT v, s FROM t ORDER BY v + 1, s":            nil,
		"SELECT v, s FROM t ORDER BY s, nope, v":          {{col: 1}},
		"SELECT * FROM t":                                 nil,
		"IF TRUE THEN SELECT v FROM t ORDER BY v; END IF": nil,
	}

	cols := []results.Column{{Name: "v", Path: []int{0}}, {Name: "s", Path: []int{1}}}

	for sql, want := range cases {
		got := queryOrder(sqlorder.Analyze(sql), cols)
		if len(got) != len(want) {
			t.Errorf("%q: %+v, want %+v", sql, got, want)

			continue
		}

		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%q key %d: %+v, want %+v", sql, i, got[i], want[i])
			}
		}
	}
}

// TestResultsQueryOrderTurns: under a query ordered ▲ by s, a click on s
// gives ▼, not the ▲ a new column starts with (it would change nothing).
func TestResultsQueryOrderTurns(t *testing.T) {
	p := queryPane(t, "SELECT v, s FROM t ORDER BY s")

	onMain(t, func() { p.ClickColumnTitle(1) })

	if !pumpUntil(t, func() bool { k, w := p.SortState(); return k == results.SortBy(1, true) && !w }) {
		k, w := p.SortState()
		t.Fatalf("a click on the query's ▲ column gave %+v (pending %v), want ▼", k, w)
	}
}

// TestResultsQueryOrderClicks: under a query ordered ▼ by s, every click
// on s turns its arrow around, and its ▼ is the server's order; the third
// click used to show ▼ again. The ▼ that returns edits the query back.
func TestResultsQueryOrderClicks(t *testing.T) {
	p := queryPane(t, "SELECT v, s FROM t ORDER BY s DESC, v")

	var edits []bool

	onMain(t, func() {
		p.OnSortEdit = func(_ results.Column, desc, _ bool) { edits = append(edits, desc) }
	})

	steps := []struct {
		want  results.SortKey
		arrow appkit.SortDir
	}{
		{results.SortBy(1, false), appkit.SortAscending},
		{results.ServerOrder, appkit.SortDescending},
		{results.SortBy(1, false), appkit.SortAscending},
		{results.ServerOrder, appkit.SortDescending},
	}

	for n, s := range steps {
		onMain(t, func() { p.ClickColumnTitle(1) })

		if !pumpUntil(t, func() bool { k, w := p.SortState(); return k == s.want && !w }) {
			k, w := p.SortState()
			t.Fatalf("click %d gave %+v (pending %v), want %+v", n+1, k, w, s.want)
		}

		onMain(t, func() {
			if got := p.SortIndicator(1); got != s.arrow {
				t.Errorf("click %d: s shows %d, want %d", n+1, got, s.arrow)
			}
		})
	}

	want := []bool{false, true, false, true}
	if len(edits) != len(want) {
		t.Fatalf("sort edits %v, want %v", edits, want)
	}

	for i := range want {
		if edits[i] != want[i] {
			t.Errorf("sort edits %v, want %v", edits, want)

			break
		}
	}
}
