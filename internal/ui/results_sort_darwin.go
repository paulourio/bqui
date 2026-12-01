//go:build darwin

package ui

import (
	"context"
	"errors"
	"iter"
	"strconv"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
)

// Sortable result columns. A click on a column title cycles ▲, ▼ and the
// server's order (results.NextSort). Small results sort on this Mac, off
// the main thread, into a results.View that maps the table's lines to the
// grid's; every reader of a grid line goes through gridLine. The view is
// for the grid only: export reads the run and keeps the server's order.
// A sort is never saved; Show and Reset drop it.

// resultSort is the pane's sort state.
type resultSort struct {
	key  results.SortKey // the shown order (zero: the server's)
	view *results.View   // key's view; nil in the server's order
	// want is the order asked for and not shown yet: it waits for the
	// remaining rows (TierFetchThenLocal) or for its worker.
	want    results.SortKey
	waiting bool
	cancel  context.CancelFunc // the running worker's (nil: none)
	gen     int                // bumped per request; stale workers are dropped
}

// gridLine maps a table line to the grid line it shows.
func (p *ResultsPane) gridLine(line int64) int64 {
	if v := p.sort.view; v != nil {
		return v.GridLine(line)
	}

	return line
}

// gridLines maps table lines to grid lines as a copy reads them.
func (p *ResultsPane) gridLines(lines iter.Seq[int64]) iter.Seq[int64] {
	v := p.sort.view
	if v == nil {
		return lines
	}

	return func(yield func(int64) bool) {
		for l := range lines {
			if !yield(v.GridLine(l)) {
				return
			}
		}
	}
}

// allLoaded reports whether the grid holds every row of the result: it
// stopped appending, and the run has no more rows to fetch on demand. A
// paged result's grid is complete after each window, so the grid alone
// cannot tell.
func (p *ResultsPane) allLoaded() bool {
	_, _, complete := p.grid.Size()

	return complete && !p.snap.More
}

// sortTier is how the shown result can be sorted by leaf column i.
func (p *ResultsPane) sortTier(i int) app.Tier {
	if p.grid == nil || i < 0 || i >= len(p.cols) {
		return app.Tier{}
	}

	rows, _, _ := p.grid.Size()
	tier := app.SortTier(app.TierInput{
		Rows: rows, Total: p.snap.TotalRows, Complete: p.allLoaded(), Kind: p.snap.Kind, Col: p.cols[i],
		Dest: p.snap.ResultTable,
	})

	// The server tier is not wired to the pane yet: name the local limit.
	if tier.Kind == app.TierServer || tier.Kind == app.TierProbe {
		return app.Tier{Reason: app.ReasonNoTable}
	}

	return tier
}

// sortClicked handles a click on a sortable column title.
func (p *ResultsPane) sortClicked(column string) {
	if i, ok := columnIndex(column); ok {
		p.requestSort(results.NextSort(p.sortTarget(), i))
	}
}

// sortTarget is the order the next click starts from: the one asked for
// while it is pending, else the shown one.
func (p *ResultsPane) sortTarget() results.SortKey {
	if p.sort.waiting {
		return p.sort.want
	}

	return p.sort.key
}

// requestSort shows the result in key's order: at once for the server's
// order, after a worker for a local sort, and after the remaining rows
// load when the result is small but not all here. A refused sort says why
// through Notify and leaves the order as it is.
func (p *ResultsPane) requestSort(key results.SortKey) {
	p.stopSort()

	if !key.On {
		p.showSort(key, nil)

		return
	}

	switch tier := p.sortTier(key.Col); tier.Kind {
	case app.TierLocal, app.TierFetchThenLocal:
		p.sort.want, p.sort.waiting = key, true
		p.continueSort()
	case app.TierNone, app.TierServer, app.TierProbe:
		if tier.Reason != "" && p.Notify != nil {
			p.Notify(tier.Reason)
		}
	}

	p.setStatus()
}

// continueSort moves a pending sort on: it asks for more rows until the
// grid is complete, then sorts it off the main thread (main thread; on
// every Update).
func (p *ResultsPane) continueSort() {
	if !p.sort.waiting || p.sort.cancel != nil || p.grid == nil {
		return
	}

	if !p.allLoaded() {
		p.requestMore()

		return
	}

	p.sort.gen++
	ctx, cancel := context.WithCancel(context.Background())
	p.sort.cancel = cancel

	g, key, gen := p.grid, p.sort.want, p.sort.gen
	col := p.cols[key.Col]

	go func() {
		v, err := results.SortView(ctx, g, col, key.Desc, results.DefaultSortLimits)

		p.post(func() { p.sortDone(gen, g, key, v, err) })
	}()
}

// sortDone shows a finished local sort, unless the pane moved on.
func (p *ResultsPane) sortDone(gen int, g *results.Grid, key results.SortKey, v *results.View, err error) {
	if gen != p.sort.gen || g != p.grid {
		return
	}

	p.sort.cancel, p.sort.waiting = nil, false

	switch {
	case errors.Is(err, context.Canceled):
	case err != nil:
		if p.Notify != nil {
			p.Notify("Could not sort: " + err.Error())
		}

		p.setStatus()
	default:
		p.showSort(key, v)
	}
}

// showSort shows key's order through v (nil: the server's order): the
// lines move, so the selection is cleared and the table scrolls to the
// top.
func (p *ResultsPane) showSort(key results.SortKey, v *results.View) {
	p.sort.key, p.sort.view = key, v

	p.Table.DeselectAll()
	p.Table.Redraw()
	p.Table.ScrollToTop()
	p.syncSortIndicators()
	p.setStatus()
}

// stopSort cancels a pending sort and its worker; the shown order stays.
func (p *ResultsPane) stopSort() {
	if p.sort.cancel != nil {
		p.sort.cancel()
	}

	p.sort.gen++
	p.sort.cancel, p.sort.waiting = nil, false
}

// dropSort forgets the sort for a new run or none (Show, Reset).
func (p *ResultsPane) dropSort() {
	p.stopSort()
	p.sort.key, p.sort.view = results.ServerOrder, nil
	p.Table.SetSortIndicators(nil, "")
}

// syncSortIndicators shows the sort's ▲/▼ in its column's title.
func (p *ResultsPane) syncSortIndicators() {
	if !p.sort.key.On {
		p.Table.SetSortIndicators(nil, "")

		return
	}

	id := colPrefix + strconv.Itoa(p.sort.key.Col)
	dir := appkit.SortAscending

	if p.sort.key.Desc {
		dir = appkit.SortDescending
	}

	p.Table.SetSortIndicators(map[string]appkit.SortDir{id: dir}, id)
}

// sortStatus is the status line's part for the sort: "sorted by total ▼",
// or "sorting by total ▼…" while it waits ("" in the server's order).
func (p *ResultsPane) sortStatus() string {
	key, verb := p.sort.key, "sorted by "
	if p.sort.waiting {
		key, verb = p.sort.want, "sorting by "
	}

	if !key.On || key.Col >= len(p.cols) {
		return ""
	}

	text := verb + p.cols[key.Col].Name + " " + sortArrow(key.Desc)
	if p.sort.waiting {
		text += "…"
	}

	return text
}

func sortArrow(desc bool) string {
	if desc {
		return "▼"
	}

	return "▲"
}

// sortItems are the column-title menu's sort items for leaf column i:
// Sort Ascending, Sort Descending and Server Order. When the column
// cannot be sorted they are disabled, with the reason as a last line.
func (p *ResultsPane) sortItems(i int) []appkit.MenuItem {
	tier := p.sortTier(i)
	ok := tier.Kind == app.TierLocal || tier.Kind == app.TierFetchThenLocal
	cur := p.sortTarget()

	item := func(title, symbol string, key results.SortKey, on bool) appkit.MenuItem {
		it := appkit.MenuItem{Title: title, Symbol: symbol}
		if on {
			it.Run = func() { p.requestSort(key) }
		}

		it.Checked = func() bool { return cur == key }

		return it
	}

	items := []appkit.MenuItem{
		item("Sort Ascending", "arrow.up", results.SortBy(i, false), ok),
		item("Sort Descending", "arrow.down", results.SortBy(i, true), ok),
		item("Server Order", "arrow.up.arrow.down", results.ServerOrder, cur.On),
	}

	if !ok && tier.Reason != "" {
		items = append(items, appkit.MenuItem{Title: tier.Reason})
	}

	return items
}

// SortState is the shown order and whether another is pending (smoke).
func (p *ResultsPane) SortState() (shown results.SortKey, pending bool) {
	return p.sort.key, p.sort.waiting
}

// ClickColumnTitle clicks leaf column i's title as a user would (smoke).
func (p *ResultsPane) ClickColumnTitle(i int) {
	p.Table.ClickHeader(colPrefix + strconv.Itoa(i))
}

// SortIndicator reads leaf column i's title arrow (smoke).
func (p *ResultsPane) SortIndicator(i int) appkit.SortDir {
	return p.Table.SortIndicator(colPrefix + strconv.Itoa(i))
}
