//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// sortedTexts reads leaf column col's text on each table line, and the
// gutter's row numbers.
func sortedTexts(p *ResultsPane, col int) (cells, gutter []string) {
	for line := range int(p.lines) {
		cells = append(cells, p.src.FitText(line, colKey(col)).Text)
		gutter = append(gutter, p.src.CellText(line, gutterID).Text)
	}

	return cells, gutter
}

// TestResultsSortLocal: clicks on a title cycle ▲, ▼ and the server's
// order over a complete grid, NULLs first ascending and last descending; the cells, the gutter, the arrow, the
// status line and copies follow the view; a new run drops the sort.
func TestResultsSortLocal(t *testing.T) {
	run := valueRun(t, 6, 2) // v: 0 1 null 3 4 5

	var p *ResultsPane

	onMain(t, func() {
		var win objc.ID

		p, win = styledPane(run, app.NewColumnStyles(nil, nil, nil))
		t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

		p.ClickColumnTitle(0)
	})

	shown := func(want results.SortKey) func() bool {
		return func() bool {
			got, pending := p.SortState()

			return got == want && !pending
		}
	}

	if !pumpUntil(t, shown(results.SortBy(0, false))) {
		t.Fatal("ascending sort never shown")
	}

	onMain(t, func() {
		cells, gutter := sortedTexts(p, 0)
		// BigQuery's default NULL order, as a server sort gives it
		// (decision D2, 2026-11-30): first ascending, last descending.
		if got := strings.Join(cells, " "); got != "null 0 1 3 4 5" {
			t.Errorf("ascending cells %q", got)
		}

		// The gutter keeps each row's place in the server's order.
		if got := strings.Join(gutter, " "); got != "3 1 2 4 5 6" {
			t.Errorf("ascending gutter %q", got)
		}

		if p.SortIndicator(0) != appkit.SortAscending || p.SortIndicator(1) != appkit.SortNone {
			t.Errorf("indicators %d %d", p.SortIndicator(0), p.SortIndicator(1))
		}

		if s := p.StatusText(); !strings.Contains(s, "sorted by v ▲") {
			t.Errorf("status %q", s)
		}

		p.ClickColumnTitle(0)
	})

	if !pumpUntil(t, shown(results.SortBy(0, true))) {
		t.Fatal("descending sort never shown")
	}

	onMain(t, func() {
		cells, _ := sortedTexts(p, 0)
		if got := strings.Join(cells, " "); got != "5 4 3 1 0 null" {
			t.Errorf("descending cells %q", got)
		}

		// Copies take the lines in the view's order.
		text, msg, ok := p.CopyText("Copy Rows", 0, []int{0, 1, 5})
		if !ok || msg != "" || text != "v\ts\n5\tx\n4\tx\nnull\tx\n" {
			t.Errorf("Copy Rows %q %q %v", text, msg, ok)
		}

		if text, _, _ := p.CopyText(CopyRowJSONPath, 1, nil); !strings.Contains(text, `"v":4`) {
			t.Errorf("Copy Row as JSON of line 1 %q", text)
		}

		p.ClickColumnTitle(1) // STRING: sorts too, ascending
	})

	if !pumpUntil(t, shown(results.SortBy(1, false))) {
		t.Fatal("a click on another column did not start its ascending sort")
	}

	onMain(t, func() {
		if p.SortIndicator(0) != appkit.SortNone || p.SortIndicator(1) != appkit.SortAscending {
			t.Errorf("indicators after switching columns %d %d", p.SortIndicator(0), p.SortIndicator(1))
		}

		p.requestSort(results.ServerOrder)

		cells, _ := sortedTexts(p, 0)
		if got := strings.Join(cells, " "); got != "0 1 null 3 4 5" {
			t.Errorf("server order cells %q", got)
		}

		if p.SortIndicator(1) != appkit.SortNone || strings.Contains(p.StatusText(), "sorted") {
			t.Errorf("server order: indicator %d, status %q", p.SortIndicator(1), p.StatusText())
		}

		p.requestSort(results.SortBy(0, true))
	})

	if !pumpUntil(t, shown(results.SortBy(0, true))) {
		t.Fatal("menu sort never shown")
	}

	next := valueRun(t, 3)

	onMain(t, func() {
		p.Show(next)

		if key, pending := p.SortState(); key.On || pending || p.SortIndicator(0) != appkit.SortNone {
			t.Errorf("a new run kept the sort: %+v %v", key, pending)
		}
	})
}

// TestResultsSortMenu: the title menu offers the sort items; a column
// that cannot be sorted shows them disabled with the reason.
func TestResultsSortMenu(t *testing.T) {
	run := valueRun(t, 4)

	onMain(t, func() {
		p, win := styledPane(run, app.NewColumnStyles(nil, nil, nil))
		defer objc.Msg(win, "close")

		titles := strings.Join(p.HeaderMenuTitles(0), "\n")
		for _, want := range []string{"Sort Ascending", "Sort Descending", "[Server Order]"} {
			if !strings.Contains(titles, want) {
				t.Errorf("menu lacks %q:\n%s", want, titles)
			}
		}

		if !p.RunHeaderMenuItem(0, "Sort Descending") {
			t.Error("Sort Descending did not run")
		}

		if _, pending := p.SortState(); !pending {
			t.Error("Sort Descending started no sort")
		}

		// A column that cannot be sorted: GEOGRAPHY values have no order.
		p.cols[1].Type = results.TypeGeography

		titles = strings.Join(p.HeaderMenuTitles(1), "\n")
		if !strings.Contains(titles, "[Sort Ascending]") || !strings.Contains(titles, "GEOGRAPHY values have no order") {
			t.Errorf("GEOGRAPHY column menu:\n%s", titles)
		}
	})
}
