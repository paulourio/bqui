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
// grid's; every reader of a grid line goes through gridLine. Larger ones
// sort on the server (results_sortserver_darwin.go): a sort job's grid
// replaces the query's on screen. Either way the sort is for the grid
// only: export, the JSON and Job tabs and restore keep the query's run in
// the server's order. A sort is never saved; Show and Reset drop it.

// resultSort is the pane's sort state.
type resultSort struct {
	key  results.SortKey // the shown order (zero: the server's)
	view *results.View   // key's local view; nil in the server's order or a server sort
	// want is the order asked for and not shown yet: it waits for the
	// remaining rows (TierFetchThenLocal), the table's size (TierProbe),
	// or a worker or sort job.
	want     results.SortKey
	waiting  bool
	server   bool               // want sorts on the server
	editSent bool               // OnSortEdit was sent for want
	cancel   context.CancelFunc // the running worker's or dry run's (nil: none)
	gen      int                // bumped per request; stale results are dropped

	// The server tier (results_sortserver_darwin.go).
	probe   tableProbe
	job     *app.Run        // the sort job (nil: none); at most one per pane
	jobKey  results.SortKey // job's order
	jobSnap app.RunSnapshot // job's last snapshot
	base    *results.Grid   // the query's grid while job's shows (nil: not shown)

	query []queryKey // the query's own order (results_queryorder_darwin.go)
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

// localLimits bound the sort on this Mac.
func (p *ResultsPane) localLimits() results.SortLimits {
	if p.sortLimits.Rows > 0 {
		return p.sortLimits
	}

	return results.DefaultSortLimits
}

// baseGrid is the query's grid, whichever grid shows.
func (p *ResultsPane) baseGrid() *results.Grid {
	if p.sort.base != nil {
		return p.sort.base
	}

	return p.grid
}

// shownRun is the run whose grid is on screen: the sort job while its
// grid shows, else the query's. Paging, copies and the rows line read it.
func (p *ResultsPane) shownRun() *app.Run {
	if p.sort.base != nil {
		return p.sort.job
	}

	return p.run
}

// shownSnap is shownRun's last snapshot.
func (p *ResultsPane) shownSnap() app.RunSnapshot {
	if p.sort.base != nil {
		return p.sort.jobSnap
	}

	return p.snap
}

// allLoaded reports whether the query's grid holds every row of the
// result: it stopped appending, and the run has no more rows to fetch on
// demand. A paged result's grid is complete after each window, so the
// grid alone cannot tell.
func (p *ResultsPane) allLoaded() bool {
	g := p.baseGrid()
	if g == nil {
		return false
	}

	_, _, complete := g.Size()

	return complete && !p.snap.More
}

// sortTier is how the query's result can be sorted by leaf column i.
func (p *ResultsPane) sortTier(i int) app.Tier {
	if i < 0 || i >= len(p.cols) {
		return app.Tier{}
	}

	return p.tierFor(p.cols[i])
}

// tierFor is how the query's result can be sorted by col.
func (p *ResultsPane) tierFor(col results.Column) app.Tier {
	g := p.baseGrid()
	if g == nil {
		return app.Tier{}
	}

	rows, _, _ := g.Size()
	pr := p.sort.probe
	tier := app.SortTier(app.TierInput{
		Rows: rows, Total: p.snap.TotalRows, Complete: p.allLoaded(), Kind: p.snap.Kind, Col: col,
		LocalRows: p.localLimits().Rows,
		Dest:      p.snap.ResultTable, DestKnown: pr.known, DestGone: pr.res.Gone, DestBytes: pr.res.Bytes, DestRows: pr.res.Rows,
	})

	// A pane without the server tier (the table preview's, a copy
	// window's) names the local limit.
	if p.Server == nil && (tier.Kind == app.TierServer || tier.Kind == app.TierProbe) {
		return app.Tier{Reason: app.ReasonNoTable}
	}

	return tier
}

// sortable reports whether a tier offers the sort items.
func sortable(t app.Tier) bool { return t.Kind != app.TierNone }

// sortClicked handles a click on a sortable column title.
func (p *ResultsPane) sortClicked(column string) {
	i, ok := columnIndex(column)
	if !ok {
		return
	}

	own := results.ServerOrder
	if q := p.sort.query; len(q) > 0 {
		own = results.SortBy(q[0].col, q[0].desc)
	}

	cur := p.sortTarget()
	next := results.NextSort(cur, own, i)
	p.requestSort(next)

	// Back to the query's own arrow on its primary column after a sort
	// that edited the query: the query gets that arrow back too.
	if !next.On && own.On && own.Col == i && cur.On && p.OnSortEdit != nil {
		tier := p.sortTier(i).Kind
		p.OnSortEdit(p.cols[i], own.Desc, tier == app.TierServer || tier == app.TierProbe)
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
// order, else once continueSort gets it there. A refused sort says why
// through Notify and leaves the order as it is.
func (p *ResultsPane) requestSort(key results.SortKey) {
	p.stopSort()

	if !key.On {
		p.closeJob()
		p.showSort(key, nil)

		if p.OnServerOrder != nil {
			p.OnServerOrder()
		}

		return
	}

	p.sort.want, p.sort.waiting, p.sort.editSent = key, true, false

	// A sort on this Mac goes ahead now; a server sort once its job
	// starts (resortReady).
	if t := p.sortTier(key.Col).Kind; (t == app.TierLocal || t == app.TierFetchThenLocal) && p.OnSortEdit != nil {
		p.sort.editSent = true
		p.OnSortEdit(p.cols[key.Col], key.Desc, false)
	}

	p.continueSort()
	p.setStatus()
}

// continueSort moves a pending sort on (main thread; on every Update): a
// small result loads its remaining rows and sorts off the main thread; a
// large one reads its result table's size, then starts a sort job.
func (p *ResultsPane) continueSort() {
	p.maybeProbe()

	if !p.sort.waiting || p.sort.cancel != nil || p.grid == nil || p.jobPending() {
		return
	}

	key := p.sort.want

	switch tier := p.sortTier(key.Col); tier.Kind {
	case app.TierLocal, app.TierFetchThenLocal:
		p.sort.server = false
		p.closeJob()

		if !p.sort.editSent && p.OnSortEdit != nil {
			p.sort.editSent = true
			p.OnSortEdit(p.cols[key.Col], key.Desc, false)
		}

		if !p.allLoaded() {
			p.requestMore()

			return
		}

		p.sortLocally(key)
	case app.TierProbe:
		p.sort.server = true
		p.startProbe() // continueSort runs again when it ends
	case app.TierServer:
		p.sort.server = true
		p.startServerSort(key)
	case app.TierNone:
		p.sort.waiting = false

		if tier.Reason != "" && p.Notify != nil {
			p.Notify(tier.Reason)
		}

		p.setStatus()
	}
}

// sortLocally sorts the query's complete grid by key off the main thread.
func (p *ResultsPane) sortLocally(key results.SortKey) {
	p.sort.gen++
	ctx, cancel := context.WithCancel(context.Background())
	p.sort.cancel = cancel

	g, gen, lim := p.grid, p.sort.gen, p.localLimits()
	col := p.cols[key.Col]

	go func() {
		v, err := results.SortView(ctx, g, col, key.Desc, lim)

		p.post(func() { p.sortDone(gen, g, key, v, err) })
	}()
}

// sortDone shows a finished local sort, unless the pane moved on.
func (p *ResultsPane) sortDone(gen int, g *results.Grid, key results.SortKey, v *results.View, err error) {
	if gen != p.sort.gen || g != p.grid {
		return
	}

	p.sort.cancel, p.sort.waiting, p.sort.editSent = nil, false, false

	switch {
	case errors.Is(err, context.Canceled):
	case err != nil:
		p.fail("Could not sort", err)

		p.setStatus()
	default:
		p.showSort(key, v)
	}
}

// showSort shows key's order through v (nil: the server's order or a
// server sort's grid): the lines move, so the selection is cleared and
// the table scrolls to the top.
func (p *ResultsPane) showSort(key results.SortKey, v *results.View) {
	p.sort.key, p.sort.view = key, v
	p.syncDecimalAlign()

	p.Table.DeselectAll()
	p.Table.Redraw()
	p.Table.ScrollToTop()
	p.syncSortIndicators()
	p.setStatus()
}

// stopSort cancels a pending sort: its worker or dry run, and a sort job
// whose grid does not show yet. The shown order stays.
func (p *ResultsPane) stopSort() {
	if p.sort.cancel != nil {
		p.sort.cancel()
	}

	if p.jobPending() {
		p.closeJob()
	}

	p.sort.gen++
	p.sort.cancel, p.sort.waiting, p.sort.server, p.sort.editSent = nil, false, false, false
}

// dropSort forgets the sort for a new run or none (Show, Reset); the
// generation keeps counting so late results are still dropped.
func (p *ResultsPane) dropSort() {
	p.stopSort()

	if j := p.sort.job; j != nil {
		go j.Close()
	}

	p.sort = resultSort{gen: p.sort.gen}
	p.Table.SetSortIndicators(nil, "")
}

// syncSortIndicators shows the sort's ▲/▼ in its column's title.
func (p *ResultsPane) syncSortIndicators() {
	if !p.sort.key.On {
		p.Table.SetSortIndicators(p.queryIndicators()) // the query's own order, if any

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
// or while it waits "sorting by total ▼…", with "on the server" and the
// job's time for a server sort ("" in the server's order).
func (p *ResultsPane) sortStatus() string {
	key, verb := p.sort.key, "sorted by "
	if p.sort.waiting {
		key, verb = p.sort.want, "sorting by "
	}

	if !key.On || key.Col >= len(p.cols) {
		return ""
	}

	text := verb + p.cols[key.Col].Name + " " + sortArrow(key.Desc)

	switch {
	case p.sort.waiting && p.sort.server:
		text += " on the server…"
		if p.jobPending() {
			text += " " + seconds(p.sort.jobSnap.Elapsed)
		}
	case p.sort.waiting:
		text += "…"
	case p.sort.base != nil:
		text += " on the server"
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
	ok := sortable(tier)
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

// SetSortLimits lowers the local sort's row limit (0: the default), so a
// smoke check can put a result over it (smoke).
func (p *ResultsPane) SetSortLimits(rows int64) {
	p.sortLimits = results.SortLimits{}
	if rows > 0 {
		p.sortLimits = results.SortLimits{Rows: rows, KeyBytes: results.DefaultSortLimits.KeyBytes}
	}
}

// SortLimitRows is the local sort's row limit (0: the default; smoke).
func (p *ResultsPane) SortLimitRows() int64 { return p.sortLimits.Rows }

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
