//go:build darwin

package ui

import (
	"iter"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
)

// copySelected copies the selected grid lines in kind (TSV or NDJSON),
// or only line when it lies outside the selection (a right-click on an
// unselected row; -1 for ⌘C). The selection is read when the copy runs
// and paged off the main thread, so its size costs the main thread
// nothing.
func (p *ResultsPane) copySelected(kind app.CopyKind, line int) {
	if p.grid == nil {
		return
	}

	sel := p.Table.Selection()

	lines := p.copyLines(sel)
	if line >= 0 && !sel.Contains(line) {
		lines = intLines([]int{line})
	}

	lines = p.gridLines(lines)

	if line < 0 && sel.Count() == 0 {
		sel.Close()

		return
	}

	startCopy(p.post, p.Notify, copyJob{
		run: p.shownRun(), NotifyError: p.notifyError,
		req: app.CopyRequest{Kind: kind, Grid: p.grid, Lines: lines}, cleanup: sel.Close,
	})
}

// copyAll copies every loaded line in kind (Copy All, Copy All as
// NDJSON), built off the main thread within the copy caps.
func (p *ResultsPane) copyAll(kind app.CopyKind) {
	if p.grid == nil {
		return
	}

	startCopy(p.post, p.Notify, copyJob{
		run: p.shownRun(), NotifyError: p.notifyError, req: p.copyAllRequest(kind),
		done: func(res app.CopyResult) { p.sample.follow("Copy All copied", res.Sample) },
	})
}

// copyAllRequest is the request of a Copy All in kind, with how much of
// the result the loaded rows cover.
func (p *ResultsPane) copyAllRequest(kind app.CopyKind) app.CopyRequest {
	return app.CopyRequest{
		Kind: kind, Grid: p.grid, Lines: p.gridLines(p.allLines(p.lines)),
		All: true, Coverage: app.SnapshotCoverage(p.shownSnap()),
	}
}

// allLines is every loaded table line, in the order a Copy All takes
// them; gridLines maps them through a sort.
func (*ResultsPane) allLines(n int64) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		for l := range n {
			if !yield(l) {
				return
			}
		}
	}
}

// copyLines is the grid lines behind the selected table rows, ascending,
// read from sel as the copy goes. Every grid copy takes its lines here.
func (*ResultsPane) copyLines(sel *appkit.Selection) iter.Seq[int64] { return selectedRows(sel) }

// selectedRows yields the selected table rows, ascending, paging sel
// as the copy goes (any goroutine).
func selectedRows(sel *appkit.Selection) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		buf := make([]int, 0, 4096)

		for from := 0; ; {
			buf = sel.Rows(from, buf)
			if len(buf) == 0 {
				return
			}

			for _, r := range buf {
				if !yield(int64(r)) {
					return
				}
			}

			from = buf[len(buf)-1] + 1
		}
	}
}

// rowLines maps logical rows of g to their first grid lines, which is
// what an NDJSON copy needs to find each row (chunk metadata only; rows
// that no longer exist are skipped).
func rowLines(g *results.Grid, rows iter.Seq[int64]) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		for r := range rows {
			line, err := g.FirstLine(r)
			if err != nil {
				continue
			}

			if !yield(line) {
				return
			}
		}
	}
}

// intLines yields lines.
func intLines(lines []int) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		for _, l := range lines {
			if !yield(int64(l)) {
				return
			}
		}
	}
}
