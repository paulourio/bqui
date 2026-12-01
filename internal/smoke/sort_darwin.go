//go:build darwin

package smoke

import (
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// sortSQL returns 30,000 fake orders: more than the first window
// (10,000) but within the local sort's 500,000 rows, so the first sort
// loads the rest before it sorts on this Mac.
const sortSQL = "SELECT order_id, created_at, customer, items, total FROM orders LIMIT 30000"

// sortResult captures the results grid's column sorting.
type sortResult struct {
	LoadedBefore             int64 // rows before the first click
	Asc, Desc, Server        bool  // each order was shown
	AscFirst, DescFirst      string
	ServerFirst              string
	AscArrow, DescArrow      appkit.SortDir
	ServerArrow              appkit.SortDir
	DescStatus               string
	CopyDesc                 string
	SkuClicked               bool // a click on items.sku started a sort
	SkuMenu                  []string
	AfterRun                 results.SortKey
	AfterRunArrow            appkit.SortDir
	AfterRunFirst, LoadedAll string
}

// sortFlow clicks order_id's title three times (▲, ▼, the server's
// order) on a result larger than its first page, copies a sorted line,
// checks that an array column ignores clicks, and runs the query again
// to see the sort dropped.
func sortFlow(s *ui.Shell) sortResult {
	var r sortResult

	waitRun(s, func() { s.SelectTab(ui.TabResults); s.RunSQL(sortSQL) })

	id := -1
	// The first line's order_id, without digit grouping.
	first := func() string {
		return strings.NewReplacer(",", "", "\u00a0", "", " ", "").Replace(cell(s.Results, id).Text)
	}
	shown := func(want results.SortKey) func() bool {
		return func() bool {
			got, pending := s.Results.SortState()

			return got == want && !pending
		}
	}

	onMain(func() {
		id = s.Results.ColumnIndex("order_id")
		r.LoadedBefore, _ = s.Results.LoadedRows()
		s.Results.ClickColumnTitle(id)
	})

	r.Asc = waitMain(loadTimeout, shown(results.SortBy(id, false)))

	onMain(func() {
		rows, _ := s.Results.LoadedRows()
		r.LoadedAll = strconv.FormatInt(rows, 10)
		r.AscFirst, r.AscArrow = first(), s.Results.SortIndicator(id)
		s.Results.ClickColumnTitle(id)
	})

	r.Desc = waitMain(loadTimeout, shown(results.SortBy(id, true)))

	onMain(func() {
		p := s.Results
		r.DescFirst, r.DescArrow, r.DescStatus = first(), p.SortIndicator(id), p.StatusText()
		r.CopyDesc, _, _ = p.CopyText("Copy Rows", 0, []int{0})
		p.ClickColumnTitle(id)
	})

	r.Server = waitMain(loadTimeout, shown(results.ServerOrder))

	onMain(func() {
		p := s.Results
		r.ServerFirst, r.ServerArrow = first(), p.SortIndicator(id)

		sku := p.ColumnIndex("items.sku")
		p.ClickColumnTitle(sku)
		r.SkuMenu = p.HeaderMenuTitles(sku)
	})

	// A click is delivered on the next turn of the main loop.
	onMain(func() {
		key, pending := s.Results.SortState()
		r.SkuClicked = key.On || pending
		s.Results.ClickColumnTitle(id) // sorted when the query runs again
	})

	waitMain(loadTimeout, shown(results.SortBy(id, false)))
	waitRun(s, func() { s.RunSQL(sortSQL) })

	onMain(func() {
		r.AfterRun, _ = s.Results.SortState()
		r.AfterRunArrow, r.AfterRunFirst = s.Results.SortIndicator(id), first()
	})

	return r
}

func sortChecks(rep *Report, r sortResult) {
	rep.check("results-sort-fetch", r.LoadedBefore < 30000 && r.LoadedAll == "30000",
		"rows before the first click %d (want < 30000), after the sort %s (want 30000)", r.LoadedBefore, r.LoadedAll)
	rep.check("results-sort-local", r.Asc && r.Desc && r.AscFirst == "1" && r.DescFirst == "30000" &&
		r.AscArrow == appkit.SortAscending && r.DescArrow == appkit.SortDescending,
		"▲ shown %v first %q arrow %d; ▼ shown %v first %q arrow %d", r.Asc, r.AscFirst, r.AscArrow, r.Desc, r.DescFirst, r.DescArrow)
	rep.check("results-sort-status", strings.Contains(r.DescStatus, "sorted by order_id ▼"), "status %q", r.DescStatus)
	rep.check("results-sort-copy", strings.Contains(r.CopyDesc, "\n30000\t"), "Copy Rows of the first ▼ line %q", r.CopyDesc)
	rep.check("results-sort-server-order", r.Server && r.ServerFirst == "1" && r.ServerArrow == appkit.SortNone,
		"server order shown %v first %q arrow %d", r.Server, r.ServerFirst, r.ServerArrow)
	rep.check("results-sort-array-disabled", !r.SkuClicked && slices.Contains(r.SkuMenu, "[Sort Ascending]"),
		"items.sku click sorted %v, menu %q", r.SkuClicked, r.SkuMenu)
	rep.check("results-sort-new-run", !r.AfterRun.On && r.AfterRunArrow == appkit.SortNone && r.AfterRunFirst == "1",
		"after running again: %+v arrow %d first %q", r.AfterRun, r.AfterRunArrow, r.AfterRunFirst)
}
