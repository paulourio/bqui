//go:build darwin

package ui

import (
	"context"
	"errors"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// The server sort tier of the results pane. A result too large to sort on
// this Mac is sorted by a query over its job's result table: the probe
// reads the table's size once the query finishes, a click dry-runs the
// sort query (asking first when it would bill 1 GiB or more), and the
// sort job's grid then replaces the query's on screen until the server's
// order, another sort, or another run. At most one sort job per pane.

// ServerSorter is what the server sort tier needs from the app (the
// Shell's resultsSorter).
type ServerSorter interface {
	// ProbeTable reads a result table's size (off the main thread).
	ProbeTable(ctx context.Context, ref bq.TableRef) (app.TableProbe, error)
	// ResortBase gives a sort job the billing project, byte limit and
	// labels of a query run now (main thread).
	ResortBase() (app.ResortRequest, error)
	// PrepareResort dry-runs the sort query and asks about its cost (off
	// the main thread).
	PrepareResort(ctx context.Context, req app.ResortRequest) (bq.QueryRequest, error)
	// StartResort starts the sort job of base's result and records it
	// with base's query file (main thread).
	StartResort(base *app.Run, q bq.QueryRequest) *app.Run
}

// probeTimeout bounds the probe's tables.get.
const probeTimeout = 30 * time.Second

// tableProbe is what the pane knows of its query's result table.
type tableProbe struct {
	tried, running, known bool
	res                   app.TableProbe
}

// jobPending reports a sort job whose grid does not show yet.
func (p *ResultsPane) jobPending() bool { return p.sort.job != nil && p.sort.base == nil }

// maybeProbe reads the result table's size once the query finishes, when
// a sort would need it, so the title menu can name the limits before a
// click.
func (p *ResultsPane) maybeProbe() {
	if p.Server == nil || p.snap.State != app.RunDone || p.sort.probe.tried || p.grid == nil {
		return
	}

	if p.tierFor(results.Column{Type: results.TypeInt64}).Kind == app.TierProbe {
		p.startProbe()
	}
}

// startProbe reads the result table's size off the main thread.
func (p *ResultsPane) startProbe() {
	pr := &p.sort.probe
	if pr.running || pr.known || p.Server == nil || p.snap.ResultTable == nil {
		return
	}

	pr.tried, pr.running = true, true
	srv, ref, run := p.Server, *p.snap.ResultTable, p.run

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		defer cancel()

		res, err := srv.ProbeTable(ctx, ref)

		p.post(func() { p.probeDone(run, res, err) })
	}()
}

// probeDone keeps the probe's answer and moves a waiting sort on. A
// failed probe stays unknown: the next click reads the table again.
func (p *ResultsPane) probeDone(run *app.Run, res app.TableProbe, err error) {
	if run != p.run {
		return
	}

	pr := &p.sort.probe
	pr.running = false

	if err != nil {
		if p.sort.waiting && p.sort.server {
			p.sort.waiting = false
			p.fail("Could not read the result table's size", err)
			p.setStatus()
		}

		return
	}

	pr.known, pr.res = true, res
	p.continueSort()
	p.setStatus()
}

// startServerSort dry-runs key's sort query off the main thread, then
// starts its job; a sort job already shown closes first (one per pane).
func (p *ResultsPane) startServerSort(key results.SortKey) {
	job, table := p.snap.Job, p.snap.ResultTable
	if job == nil || table == nil || p.Server == nil {
		p.sort.waiting = false
		p.notify(app.ReasonNoTable)

		return
	}

	req, err := p.Server.ResortBase()
	if err != nil {
		p.sort.waiting = false
		p.fail("Could not sort on the server", err)

		return
	}

	p.closeJob()

	req.Job, req.Table, req.Col, req.Desc = *job, *table, p.cols[key.Col], key.Desc

	p.sort.gen++
	ctx, cancel := context.WithCancel(context.Background())
	p.sort.cancel = cancel
	req.Confirm = func(billed int64) bool { return p.confirmResort(ctx, billed) }

	srv, gen := p.Server, p.sort.gen

	go func() {
		q, err := srv.PrepareResort(ctx, req)

		p.post(func() { p.resortReady(gen, key, q, err) })
	}()
}

// resortReady starts the prepared sort job, unless the pane moved on.
func (p *ResultsPane) resortReady(gen int, key results.SortKey, q bq.QueryRequest, err error) {
	if gen != p.sort.gen {
		return
	}

	p.sort.cancel = nil

	if err != nil {
		p.sort.waiting = false
		p.resortFailed(err)

		return
	}

	run := p.Server.StartResort(p.run, q)
	p.sort.job, p.sort.jobKey = run, key

	if p.OnSortEdit != nil {
		p.OnSortEdit(p.cols[key.Col], key.Desc, true)
	}

	p.jobUpdate(run)
}

// jobUpdate follows the sort job: its grid replaces the query's once its
// first rows arrive; a failure says why and keeps the order shown.
func (p *ResultsPane) jobUpdate(r *app.Run) {
	snap := r.Snapshot()
	p.sort.jobSnap = snap

	switch snap.State {
	case app.RunFailed, app.RunCancelled:
		// No other sort waits while a job runs: a new one closes it first.
		p.closeJob()
		p.sort.waiting, p.sort.server = false, false

		if snap.State == app.RunFailed {
			p.resortFailed(app.ResortFailure(snap.Err))
		}

		p.setStatus()

		return
	case app.RunRunning, app.RunFetching, app.RunDone:
	}

	g := snap.Grid
	if g == nil {
		p.setStatus() // the job's time

		return
	}

	_, lines, _ := g.Size()

	switch {
	case p.sort.base == nil && (lines > 0 || snap.State == app.RunDone):
		p.sort.base, p.grid, p.lines = p.grid, g, lines
		p.src.forget()
		p.syncDecimalAlign()
		p.Table.Reload()
		p.sort.waiting, p.sort.server = false, false
		p.showSort(p.sort.jobKey, nil)
		p.syncScales()
	case p.sort.base != nil && lines != p.lines:
		p.lines = lines
		decChanged := p.syncDecimalAlign()
		p.Table.NoteRowsChanged()
		if decChanged {
			p.Table.Redraw()
		}
	}

	p.setStatus()
}

// closeJob closes the sort job, off the main thread, and puts the
// query's grid back on screen if the job's showed.
func (p *ResultsPane) closeJob() {
	j := p.sort.job
	if j == nil {
		return
	}

	p.sort.job, p.sort.jobSnap = nil, app.RunSnapshot{}
	go j.Close()

	b := p.sort.base
	if b == nil {
		return
	}

	p.sort.base, p.grid = nil, b
	_, p.lines, _ = b.Size()
	p.src.forget()
	p.syncDecimalAlign()
	p.Table.Reload()
	p.sort.key, p.sort.view = results.ServerOrder, nil
	p.syncSortIndicators()
	p.syncScales()
}

// resortFailed says why a server sort did not run. A declined cost and a
// cancel say nothing; an expired table also disables the sort items.
func (p *ResultsPane) resortFailed(err error) {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, app.ErrResortDeclined):
	case errors.Is(err, app.ErrResultExpired):
		p.sort.probe.known, p.sort.probe.res = true, app.TableProbe{Gone: true}
		p.notify(app.ReasonExpired)
	default:
		p.fail("Could not sort on the server", err)
	}

	p.setStatus()
}

// confirmResort asks on the main thread whether to run a sort that bills
// about billed bytes; a cancelled sort declines (off the main thread).
func (p *ResultsPane) confirmResort(ctx context.Context, billed int64) bool {
	answer := make(chan bool, 1)

	p.post(func() {
		if ctx.Err() != nil {
			answer <- false

			return
		}

		answer <- p.askResort(billed)
	})

	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		return false
	}
}

// askResort is the cost question (main thread).
func (p *ResultsPane) askResort(billed int64) bool {
	if p.confirmSort != nil {
		return p.confirmSort(billed)
	}

	return appkit.Confirm("Sort on the server?",
		"About "+app.Bytes(billed)+" will be billed to sort this result on the server.",
		"Sort", "Cancel") == appkit.AlertFirst
}

// SetSortConfirm answers the server sort's cost question instead of the
// alert (smoke checks; nil: the alert).
func (p *ResultsPane) SetSortConfirm(answer func(billed int64) bool) { p.confirmSort = answer }

// runSQL is the query text of a run: its request's, or for a job opened
// from History or a restore, the job's.
func runSQL(s app.RunSnapshot) string {
	if s.SQL != "" {
		return s.SQL
	}

	if j := s.JobDetails; j != nil && j.Configuration != nil && j.Configuration.Query != nil {
		return j.Configuration.Query.Query
	}

	return ""
}
