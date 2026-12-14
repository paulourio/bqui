package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/results"
)

// ChartJob asks the chart worker for one build (ChartStep.Build) or one
// relayout (ChartStep.Relayout).
type ChartJob struct {
	Gen int
	// Grid is the shown run's result (nil: the run has no rows).
	Grid *results.Grid
	// Picks are the user's (nil: the automatic choice).
	Picks   *chartdata.Picks
	Options chartdata.Options
	// Columns is the plot's width in pixel columns, for the lines.
	Columns int
	// Relayout, when set, is the chart on screen: only its lines are laid
	// out again, for Columns.
	Relayout *chartdata.Chart
}

// ChartResult is what one job, or one catch-up of a chart cut by memory,
// produced. Every job gets exactly one result with its Gen; catch-ups
// carry the Gen of the job that built the chart they replace.
type ChartResult struct {
	Gen      int
	CatchUp  bool
	Relayout bool
	// Handover (with CatchUp) says a catch-up rebuild of Chart, the chart
	// shown, starts and takes over its memory: keep drawing its lines but
	// do not hover it until the catch-up's own result arrives.
	Handover bool
	// Resolved is the picks matched against the grid's columns (full
	// builds with a grid).
	Resolved chartdata.Resolved
	// Chart is nil when nothing is drawn: no grid, NoChart, or Err. A
	// relayout's Chart is the job's Relayout chart.
	Chart       *chartdata.Chart
	Lines       []chart.Line
	Downsampled bool
	// Heat summarizes a heatmap's cell values for its colour scale,
	// computed with the build (HeatOK false for other kinds, a relayout,
	// or no finite cell).
	Heat   colorscale.Stats
	HeatOK bool
	// Err is why the build stopped: context.Canceled when it was cancelled
	// (a newer run), results.ErrClosed when its run closed.
	Err error
	// Job is the job the result answers (for a catch-up, the job of the
	// chart it rebuilds): the grid and options a chart was built from.
	Job ChartJob
}

// Cancelled reports whether the build was cut short because its run was
// replaced, not because it failed.
func (r ChartResult) Cancelled() bool {
	return errors.Is(r.Err, context.Canceled) || errors.Is(r.Err, results.ErrClosed) ||
		errors.Is(r.Err, chartdata.ErrReleased)
}

// ChartWorker builds one pane's charts on its own goroutine, one job at a
// time. It owns the pane's chartdata.Table and reuses it while the picks
// read the same columns of the same grid. After each job it follows the
// catch-up protocol of chartdata (Table.CanChartMore): the newest chart it
// built, when cut because other charts held the shared budget, is rebuilt
// once memory is freed, until it is whole. A new job interrupts the wait;
// after the job (a relayout included) the wait resumes for the newest
// chart. Cancel stops the wait until the next job.
//
// The pane releases the charts it receives (when replaced, dropped as
// stale, or cleared); the worker releases its table on a new grid or
// columns, on Drop and when it stops after Close.
type ChartWorker struct {
	post func(ChartResult) // called on the worker goroutine

	mu      sync.Mutex
	pending *ChartJob
	cancel  context.CancelFunc // the running build's
	grid    *results.Grid      // the running build's grid
	closed  bool
	stopped bool // Cancel: no catch-up until the next job
	drop    bool // Drop: release the table before the next job

	// kick wakes the worker: a job is pending, or Cancel, Drop or Close
	// was called. It is a hint: the worker re-reads the state under mu,
	// so a stale token only costs one more look.
	kick chan struct{}
	done chan struct{}

	// Owned by the worker goroutine.
	table *chartdata.Table
	last  lastChart

	// afterAnswer, when set (tests), runs between CanChartMore's answer
	// and the wait on its channel.
	afterAnswer func()

	// What tests wait on instead of sleeping: the catch-up is waiting for
	// memory (catchUpWaiting; catchUpWaits counts those waits), or the
	// worker is waiting for a job (idle).
	catchUpWaiting atomic.Bool
	catchUpWaits   atomic.Int64
	idle           atomic.Bool
}

// lastChart is the newest chart the worker built, with the job and picks
// it came from: what a catch-up rebuilds. A relayout of it updates the
// columns its lines are laid out for.
type lastChart struct {
	chart *chartdata.Chart
	job   ChartJob
	r     chartdata.Resolved
}

// NewChartWorker starts a worker that hands each result to post, on the
// worker goroutine.
func NewChartWorker(post func(ChartResult)) *ChartWorker {
	w := &ChartWorker{post: post, kick: make(chan struct{}, 1), done: make(chan struct{})}
	go w.loop()

	return w
}

// Submit queues job. A job still waiting is replaced (its result says
// Canceled); the running job finishes first, unless it reads another grid
// than job, which cancels it. O(1): safe on the main thread.
func (w *ChartWorker) Submit(job ChartJob) {
	w.mu.Lock()

	if w.closed {
		w.mu.Unlock()

		return
	}

	old := w.pending
	w.pending = &job

	if w.cancel != nil && job.Relayout == nil && job.Grid != w.grid {
		w.cancel() // it reads a run no longer shown
	}
	w.mu.Unlock()

	if old != nil {
		w.post(ChartResult{Gen: old.Gen, Relayout: old.Relayout != nil, Err: context.Canceled})
	}

	w.wake()
}

// Cancel stops the running build and any catch-up until the next job (a
// new run is shown, or the run failed). O(1).
func (w *ChartWorker) Cancel() {
	w.mu.Lock()
	w.stopped = true

	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()

	w.wake()
}

// Drop cancels like Cancel and releases the table, so a pane whose tab
// stays hidden gives its rows back to the shared budget; the next job
// reads them again. O(1).
func (w *ChartWorker) Drop() {
	w.mu.Lock()
	w.drop = true
	w.mu.Unlock()

	w.Cancel()
}

// Close stops the worker without waiting for it: the running build is
// cancelled, a pending job gets its Canceled result, and the worker
// releases its table once the build has stopped (within one pass). O(1):
// safe on the main thread.
func (w *ChartWorker) Close() {
	w.mu.Lock()

	if w.closed {
		w.mu.Unlock()

		return
	}

	w.closed = true
	old := w.pending
	w.pending = nil

	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()

	if old != nil {
		w.post(ChartResult{Gen: old.Gen, Relayout: old.Relayout != nil, Err: context.Canceled})
	}

	w.wake()
}

// wait waits until the worker stopped after Close (tests).
func (w *ChartWorker) wait() { <-w.done }

func (w *ChartWorker) wake() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

func (w *ChartWorker) loop() {
	defer close(w.done)

	for {
		job, ctx, ok := w.next()
		if !ok {
			w.releaseTable()

			return
		}

		w.serve(ctx, job)
		w.finish()
		w.catchUp()
	}
}

func (w *ChartWorker) releaseTable() {
	if w.table != nil {
		w.table.Release()
	}

	w.table, w.last = nil, lastChart{}
}

// next waits for a job; false once the worker is closed.
func (w *ChartWorker) next() (ChartJob, context.Context, bool) {
	for {
		w.mu.Lock()

		if w.closed {
			w.mu.Unlock()

			return ChartJob{}, nil, false
		}

		drop := w.drop
		w.drop = false

		if drop {
			w.mu.Unlock()
			w.releaseTable()

			continue
		}

		if job := w.pending; job != nil {
			w.pending, w.stopped = nil, false
			ctx, cancel := context.WithCancel(context.Background())
			w.cancel, w.grid = cancel, job.Grid
			w.mu.Unlock()

			return *job, ctx, true
		}

		w.mu.Unlock()
		w.idle.Store(true)
		<-w.kick
		w.idle.Store(false)
	}
}

// interrupted reports whether the catch-up must give way: a job is
// pending, or the worker was cancelled, dropped or closed.
func (w *ChartWorker) interrupted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.closed || w.pending != nil || w.stopped || w.drop
}

// begin makes the context of a catch-up rebuild of grid, which Cancel,
// Close and a job for another grid cancel; false when the catch-up must
// give way.
func (w *ChartWorker) begin(grid *results.Grid) (context.Context, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed || w.pending != nil || w.stopped || w.drop {
		return nil, false
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.cancel, w.grid = cancel, grid

	return ctx, true
}

func (w *ChartWorker) finish() {
	w.mu.Lock()
	if w.cancel != nil {
		w.cancel()
		w.cancel, w.grid = nil, nil
	}
	w.mu.Unlock()
}

// serve runs job and posts its result. A full build becomes the newest
// chart (none when it drew nothing); a relayout of the newest chart sets
// the columns its catch-up lays out for.
func (w *ChartWorker) serve(ctx context.Context, job ChartJob) {
	if c := job.Relayout; c != nil {
		res := ChartResult{Gen: job.Gen, Relayout: true, Chart: c, Job: job}
		res.Lines, res.Downsampled, res.Err = c.Lines(ctx, job.Columns)
		w.post(res)

		if c == w.last.chart {
			w.last.job.Columns = job.Columns
		}

		return
	}

	res := ChartResult{Gen: job.Gen, Job: job}
	w.last = lastChart{}

	if job.Grid == nil {
		w.post(res)

		return
	}

	r := chartdata.Resolve(job.Picks, job.Grid.Columns())
	res.Resolved = r

	if r.NoChart != "" {
		w.post(res)

		return
	}

	if w.table == nil || !w.table.Matches(job.Grid, r) {
		if w.table != nil {
			w.table.Release()
		}

		w.table = chartdata.NewTable(job.Grid, r)
	}

	res.Chart, res.Lines, res.Downsampled, res.Err = w.build(ctx, job, r)
	res.Heat, res.HeatOK = heatStats(res.Chart)
	w.post(res)

	if res.Chart != nil {
		w.last = lastChart{chart: res.Chart, job: job, r: r}
	}
}

// build extends the table, aggregates and lays out lines. On an error no
// chart is returned (and none is kept). A grid that closed after rows
// were read (the next run replaced it, and the user changed the picks of
// the chart still shown) charts the rows already read.
func (w *ChartWorker) build(ctx context.Context, job ChartJob, r chartdata.Resolved) (*chartdata.Chart, []chart.Line, bool, error) {
	if err := w.table.Extend(ctx); err != nil && (!errors.Is(err, results.ErrClosed) || w.table.Rows() == 0) {
		return nil, nil, false, err
	}

	c, err := chartdata.Build(ctx, w.table, r, job.Options)
	if err != nil {
		return nil, nil, false, err
	}

	lines, down, err := c.Lines(ctx, job.Columns)
	if err != nil {
		c.Release()

		return nil, nil, false, err
	}

	return c, lines, down, nil
}

// heatStats summarizes the cells of c when it is a heatmap (ok false
// otherwise): O(cells log cells), at most MaxHeatCols × MaxHeatRows
// cells, off the main thread.
func heatStats(c *chartdata.Chart) (colorscale.Stats, bool) {
	if c == nil || c.Kind != chartdata.Heatmap {
		return colorscale.Stats{}, false
	}

	return colorscale.Summarize(c.HeatValues())
}

// catchUp rebuilds the newest chart while it is cut because other charts
// held the budget, whenever chartdata offers a catch-up, until it is
// whole or the catch-up must give way (a job pending, Cancel, Drop or
// Close). It follows chartdata's protocol (Table.CanChartMore, round 4):
// wait only on the channel returned with a refusal; an offered catch-up
// reserves its gain and its Build takes over the shown chart's memory, so
// the pane is told first (Handover) to keep drawing the shown lines
// without hovering them, and every rebuild, even a failed one, posts a
// result that ends the pause. A catch-up not built is cancelled,
// returning its room. A wake-up that is not for the catch-up (a stale
// kick) only makes it ask again.
func (w *ChartWorker) catchUp() {
	for w.last.chart != nil && w.last.chart.Rows.MemoryCut {
		if w.interrupted() {
			return
		}

		cu, freed := w.table.CanChartMore(w.last.chart)

		if w.afterAnswer != nil {
			w.afterAnswer()
		}

		if cu == nil {
			w.catchUpWaits.Add(1)
			w.catchUpWaiting.Store(true)

			select {
			case <-freed:
			case <-w.kick:
			}

			w.catchUpWaiting.Store(false)

			continue
		}

		l := w.last

		ctx, ok := w.begin(l.job.Grid)
		if !ok {
			cu.Cancel()

			return
		}

		w.post(ChartResult{Gen: l.job.Gen, CatchUp: true, Handover: true, Chart: l.chart})
		res := ChartResult{Gen: l.job.Gen, CatchUp: true, Resolved: l.r, Job: l.job}

		// A failed Build keeps the shown chart's memory hold: it stays as
		// it was.
		if res.Chart, res.Err = cu.Build(ctx, l.r, l.job.Options); res.Err == nil {
			res.Lines, res.Downsampled, res.Err = res.Chart.Lines(ctx, l.job.Columns)
			if res.Err != nil {
				res.Chart.Release()
				res.Chart = nil
			}
		}

		res.Heat, res.HeatOK = heatStats(res.Chart)

		w.finish()
		w.post(res)

		if res.Err != nil {
			w.last = lastChart{}

			return
		}

		w.last.chart = res.Chart
	}
}
