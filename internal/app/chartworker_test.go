package app

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/results"
)

// genChunkStore generates a grid's rows on Load, so a million-row grid
// costs no memory until a chart reads it.
type genChunkStore struct {
	chunk int
	gen   func(row int64) []any
}

func (s *genChunkStore) Load(ci int) ([][]any, error) {
	rows := make([][]any, s.chunk)
	for i := range rows {
		rows[i] = s.gen(int64(ci*s.chunk + i))
	}

	return rows, nil
}

// lineGrid is a complete grid of n rows: a TIMESTAMP X and ys FLOAT64 Y
// columns, with the picks that chart them.
func lineGrid(n, ys int) (*results.Grid, chartdata.Picks) {
	const chunk = 1024

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fs := []results.Field{{Name: "ts", Type: results.TypeTimestamp}}
	p := chartdata.Picks{X: "ts"}

	for j := range ys {
		fs = append(fs, results.Field{Name: fmt.Sprintf("y%d", j), Type: results.TypeFloat64})
		p.Y = append(p.Y, fmt.Sprintf("y%d", j))
	}

	g := results.NewGrid(fs, &genChunkStore{chunk: chunk, gen: func(i int64) []any {
		row := []any{start.Add(time.Duration(i) * time.Second)}
		for j := range ys {
			row = append(row, float64((i*7+int64(j))%1000))
		}

		return row
	}})

	ones := make([]int, chunk)
	for i := range ones {
		ones[i] = 1
	}

	for left := n; left > 0; left -= chunk {
		g.AddChunk(ones[:min(left, chunk)])
	}

	g.Finish(nil)

	return g, p
}

// chartPane is a worker with the main thread's side of the protocol:
// it keeps the chart shown and releases the one it replaces.
type chartPane struct {
	w       *ChartWorker
	results chan ChartResult

	mu    sync.Mutex
	shown *chartdata.Chart
}

func newChartPane() *chartPane {
	p := &chartPane{results: make(chan ChartResult, 64)}
	p.w = NewChartWorker(func(r ChartResult) { p.results <- r })

	return p
}

// next waits for a result and shows it.
func (p *chartPane) next(t *testing.T) ChartResult {
	t.Helper()

	select {
	case r := <-p.results:
		if r.Chart != nil && !r.Handover {
			p.mu.Lock()
			if old := p.shown; old != nil && old != r.Chart {
				old.Release()
			}
			p.shown = r.Chart
			p.mu.Unlock()
		}

		return r
	case <-time.After(20 * time.Second):
		t.Fatal("no chart result")

		return ChartResult{}
	}
}

// close releases the shown chart and stops the worker (the window
// closed).
func (p *chartPane) close() {
	p.w.Close()
	p.w.wait() // the table is released when the worker stops

	p.mu.Lock()
	if p.shown != nil {
		p.shown.Release()
	}
	p.mu.Unlock()
}

func job(gen int, g *results.Grid, p *chartdata.Picks) ChartJob {
	rows, _, complete := g.Size()

	return ChartJob{
		Gen: gen, Grid: g, Picks: p, Columns: 800,
		Options: chartdata.Options{Loaded: rows, Total: rows, Complete: complete, Loc: time.UTC},
	}
}

func TestChartWorkerBuilds(t *testing.T) {
	p := newChartPane()
	defer p.close()

	g, picks := lineGrid(5000, 2)

	p.w.Submit(job(1, g, nil)) // automatic: ts over y0, y1

	r := p.next(t)
	if r.Err != nil || r.Gen != 1 || r.Chart == nil || !r.Resolved.Auto {
		t.Fatalf("result gen %d, err %v, chart %v, auto %v", r.Gen, r.Err, r.Chart != nil, r.Resolved.Auto)
	}

	if len(r.Chart.Series) != 2 || r.Chart.Rows.Charted != 5000 || len(r.Lines) != 2 || !r.Downsampled {
		t.Fatalf("series %d, charted %d, lines %d, downsampled %v",
			len(r.Chart.Series), r.Chart.Rows.Charted, len(r.Lines), r.Downsampled)
	}

	// A relayout lays out the shown chart's lines only.
	p.w.Submit(ChartJob{Gen: 2, Relayout: r.Chart, Columns: 100000})

	re := p.next(t)
	if !re.Relayout || re.Chart != r.Chart || re.Downsampled || re.Err != nil {
		t.Fatalf("relayout: same chart %v, downsampled %v, err %v", re.Chart == r.Chart, re.Downsampled, re.Err)
	}

	// Picks naming a column the grid lacks: no chart, the reason said.
	missing := picks
	missing.X = "day"
	p.w.Submit(job(3, g, &missing))

	if r := p.next(t); r.Chart != nil || r.Resolved.NoChart == "" {
		t.Fatalf("missing X: chart %v, no-chart %q", r.Chart != nil, r.Resolved.NoChart)
	}

	// No grid (a statement without rows): an empty result.
	p.w.Submit(ChartJob{Gen: 4})

	if r := p.next(t); r.Chart != nil || r.Err != nil || r.Gen != 4 {
		t.Fatalf("no grid: %+v", r)
	}
}

// TestChartWorkerCancelsAClosedRun: a job reading a grid whose run closed
// ends as cancelled, not as a failure.
func TestChartWorkerCancelsAClosedRun(t *testing.T) {
	p := newChartPane()
	defer p.close()

	g := results.NewGrid([]results.Field{{Name: "x", Type: results.TypeString}, {Name: "y", Type: results.TypeInt64}}, closedStore{})
	g.AddChunk([]int{1, 1})

	p.w.Submit(job(1, g, nil))

	if r := p.next(t); r.Chart != nil || !r.Cancelled() {
		t.Fatalf("closed grid: chart %v, err %v", r.Chart != nil, r.Err)
	}

	// Control: an ordinary failure is not a cancellation.
	if (ChartResult{Err: errors.New("disk full")}).Cancelled() {
		t.Fatal("a failure counted as cancelled")
	}
}

// closedStore is the store of a run that closed (its spill file is gone).
type closedStore struct{}

func (closedStore) Load(int) ([][]any, error) { return nil, results.ErrClosed }

// TestChartWorkersShareTheBudget: two panes (two windows) chart a
// million rows each on the process-wide chart budget. The second is cut
// by memory while the first shows; once the first window closes, the
// second catches up to a whole chart on its own. The release happens
// between CanChartMore's answer and the wait, which must still wake it.
func TestChartWorkersShareTheBudget(t *testing.T) {
	for _, between := range []bool{false, true} {
		t.Run(fmt.Sprintf("release between answer and wait %v", between), func(t *testing.T) {
			a, b := newChartPane(), newChartPane()
			defer b.close()

			ga, pa := lineGrid(chartdata.MaxRows, 4)
			gb, pb := lineGrid(chartdata.MaxRows, 4)

			a.w.Submit(job(1, ga, &pa))

			ra := a.next(t)
			if ra.Chart == nil || ra.Chart.Rows.MemoryCut || ra.Chart.Rows.Charted != chartdata.MaxRows {
				t.Fatalf("first pane: err %v, cut %v", ra.Err, ra.Chart != nil && ra.Chart.Rows.MemoryCut)
			}

			var once sync.Once

			answered := make(chan struct{})
			b.w.afterAnswer = func() {
				once.Do(func() {
					if between {
						a.close()
					}

					close(answered)
				})
			}

			b.w.Submit(job(1, gb, &pb))

			rb := b.next(t)
			if rb.Chart == nil || !rb.Chart.Rows.MemoryCut || rb.Chart.Rows.Charted >= chartdata.MaxRows {
				t.Fatalf("second pane: err %v, charted %v; want cut by memory", rb.Err, rb.Chart != nil && rb.Chart.Rows.MemoryCut)
			}

			select {
			case <-answered:
			case <-time.After(20 * time.Second):
				t.Fatal("the cut chart never asked CanChartMore")
			}

			// Control: while the first pane shows its chart, no catch-up.
			if !between {
				select {
				case r := <-b.results:
					t.Fatalf("catch-up while the budget is held: %d rows", r.Chart.Rows.Charted)
				case <-time.After(300 * time.Millisecond):
				}

				a.close()
			}

			for {
				if h := b.next(t); !h.Handover || !h.CatchUp {
					t.Fatalf("catch-up without a handover first: %+v", h)
				}

				r := b.next(t)
				if !r.CatchUp || r.Handover || r.Gen != 1 || r.Chart == nil {
					t.Fatalf("catch-up result: catch-up %v, gen %d, err %v", r.CatchUp, r.Gen, r.Err)
				}

				if !r.Chart.Rows.MemoryCut {
					if r.Chart.Rows.Charted != chartdata.MaxRows {
						t.Fatalf("whole chart of %d rows", r.Chart.Rows.Charted)
					}

					return
				}
			}
		})
	}
}

// TestChartWorkerNewJobStopsCatchUp: a pane waiting to catch up serves a
// new job at once.
func TestChartWorkerNewJobStopsCatchUp(t *testing.T) {
	a, b := newChartPane(), newChartPane()
	defer a.close()
	defer b.close()

	ga, pa := lineGrid(chartdata.MaxRows, 4)
	gb, pb := lineGrid(chartdata.MaxRows, 4)

	a.w.Submit(job(1, ga, &pa))
	a.next(t)
	b.w.Submit(job(1, gb, &pb))

	if r := b.next(t); r.Chart == nil || !r.Chart.Rows.MemoryCut {
		t.Fatal("second pane not cut by memory")
	}

	small, _ := lineGrid(100, 1)
	b.w.Submit(job(2, small, nil))

	if r := b.next(t); r.Gen != 2 || r.CatchUp || r.Chart == nil || r.Chart.Rows.Charted != 100 {
		t.Fatalf("new job during the catch-up wait: gen %d, catch-up %v, err %v", r.Gen, r.CatchUp, r.Err)
	}
}

// TestChartWorkerReplacedJob: a job replaced before it starts still gets
// its result, so the pane's lifecycle sees every build end.
func TestChartWorkerReplacedJob(t *testing.T) {
	w := &ChartWorker{kick: make(chan struct{}, 1), done: make(chan struct{})}

	var got []ChartResult

	w.post = func(r ChartResult) { got = append(got, r) }

	g, _ := lineGrid(10, 1)
	w.Submit(job(1, g, nil)) // no worker goroutine yet: stays pending
	w.Submit(job(2, g, nil))

	if len(got) != 1 || got[0].Gen != 1 || !got[0].Cancelled() {
		t.Fatalf("replaced job's result: %+v", got)
	}

	w.Close()

	if len(got) != 2 || got[1].Gen != 2 || !got[1].Cancelled() {
		t.Fatalf("closed with a pending job: %+v", got)
	}
}

// show takes results until one carries a chart, and shows it.
func (p *chartPane) show(t *testing.T) ChartResult {
	t.Helper()

	for {
		if r := p.next(t); r.Chart != nil && !r.Handover {
			return r
		}
	}
}

// waitWhole shows results until a chart is not cut by memory; false
// when none comes within d (the last rows charted).
func (p *chartPane) waitWhole(t *testing.T, d time.Duration) (ChartResult, bool) {
	t.Helper()

	deadline := time.After(d)

	var last ChartResult

	for {
		select {
		case r := <-p.results:
			if r.Chart != nil && !r.Handover {
				p.mu.Lock()
				if old := p.shown; old != nil && old != r.Chart {
					old.Release()
				}
				p.shown = r.Chart
				p.mu.Unlock()

				last = r
				if !r.Chart.Rows.MemoryCut {
					return r, true
				}
			}
		case <-deadline:
			return last, false
		}
	}
}

// cutPanes are two windows of a million rows each: a shows its whole
// chart, b's chart is cut by memory and waits to catch up.
func cutPanes(t *testing.T) (a, b *chartPane, gb *results.Grid, pb chartdata.Picks) {
	t.Helper()

	a, b = newChartPane(), newChartPane()
	t.Cleanup(b.close)

	ga, pa := lineGrid(chartdata.MaxRows, 4)
	gb, pb = lineGrid(chartdata.MaxRows, 4)

	a.w.Submit(job(1, ga, &pa))
	a.show(t)
	b.w.Submit(job(1, gb, &pb))

	if r := b.show(t); !r.Chart.Rows.MemoryCut {
		t.Fatal("second pane not cut by memory")
	}

	b.waitCatchUp(t)

	return a, b, gb, pb
}

// waitCatchUp waits until the worker's catch-up waits for memory. Called
// after the result of the worker's last job was taken, a wait it sees
// is the one that follows that job.
func (p *chartPane) waitCatchUp(t *testing.T) {
	t.Helper()

	waitUntil(t, "the catch-up to wait for memory", p.w.catchUpWaiting.Load)
}

// TestChartWorkerCatchesUpAfterAJob: the cut window gets a job during
// its wait (the same picks rebuilt, or the aggregation changed), and
// still catches up once the other window closes: the job's wake-up must
// not end the catch-up that follows it.
func TestChartWorkerCatchesUpAfterAJob(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprintf("picks changed %v", change), func(t *testing.T) {
			a, b, gb, pb := cutPanes(t)

			if change {
				pb.Agg = chartdata.Avg
			}

			b.w.Submit(job(2, gb, &pb))

			if r := b.show(t); r.Gen != 2 || !r.Chart.Rows.MemoryCut {
				t.Fatalf("gen %d, cut %v", r.Gen, r.Chart.Rows.MemoryCut)
			}

			b.waitCatchUp(t)
			a.close()

			r, ok := b.waitWhole(t, 20*time.Second)
			if !ok || r.Chart.Rows.Charted != chartdata.MaxRows || r.Gen != 2 {
				t.Fatalf("no whole chart after the other window closed: %d rows", r.Chart.Rows.Charted)
			}
		})
	}
}

// TestChartWorkerCatchesUpAfterARelayout: the cut window resizes during
// its wait; it still catches up, and lays the whole chart out for the
// new width.
func TestChartWorkerCatchesUpAfterARelayout(t *testing.T) {
	a, b, _, _ := cutPanes(t)

	b.mu.Lock()
	shown := b.shown
	b.mu.Unlock()

	b.w.Submit(ChartJob{Gen: 2, Relayout: shown, Columns: 600})

	if re := b.next(t); !re.Relayout || re.Err != nil {
		t.Fatalf("relayout: %+v", re)
	}

	b.waitCatchUp(t)
	a.close()

	r, ok := b.waitWhole(t, 20*time.Second)
	if !ok || r.Job.Columns != 600 || !r.CatchUp {
		t.Fatalf("after a relayout: whole %v, laid out for %d columns, catch-up %v", ok, r.Job.Columns, r.CatchUp)
	}
}

// TestChartWorkerCancelStopsCatchUp: after Cancel (a new run shown) the
// old chart does not catch up; the next job's chart does.
func TestChartWorkerCancelStopsCatchUp(t *testing.T) {
	a, b, gb, pb := cutPanes(t)

	b.w.Cancel()
	waitUntil(t, "the worker to give up its catch-up", b.w.idle.Load)
	a.close()

	if r, ok := b.waitWhole(t, time.Second); ok {
		t.Fatalf("caught up after Cancel: %d rows", r.Chart.Rows.Charted)
	}

	// Control: a job after the Cancel catches up again (the budget is
	// free now, so it is whole at once or after one catch-up).
	b.w.Submit(job(2, gb, &pb))

	if _, ok := b.waitWhole(t, 20*time.Second); !ok {
		t.Fatal("no whole chart for the job after Cancel")
	}
}

// TestChartWorkerDropGivesBackTheBudget: a pane whose tab stays hidden
// drops its table (and the pane its chart): the cut window catches up.
func TestChartWorkerDropGivesBackTheBudget(t *testing.T) {
	a, b, _, _ := cutPanes(t)
	defer a.close()

	a.mu.Lock()
	a.shown.Release()
	a.shown = nil
	a.mu.Unlock()

	// Control: releasing the chart alone leaves the table's rows held.
	if _, ok := b.waitWhole(t, time.Second); ok {
		t.Fatal("caught up while the other table still held its rows")
	}

	a.w.Drop()

	if _, ok := b.waitWhole(t, 20*time.Second); !ok {
		t.Fatal("no catch-up after the other pane dropped its table")
	}
}

// TestChartWorkerCloseDoesNotWait: Close returns at once while the
// worker is busy (here held in its post of a result, as a long build pass
// would hold it); the worker stops on its own once free.
func TestChartWorkerCloseDoesNotWait(t *testing.T) {
	g, pk := lineGrid(1000, 1)
	busy, release := make(chan struct{}), make(chan struct{})

	var once sync.Once

	w := NewChartWorker(func(r ChartResult) {
		if r.Chart != nil && !r.Handover {
			r.Chart.Release()
		}

		once.Do(func() { close(busy); <-release })
	})

	w.Submit(job(1, g, &pk))
	<-busy

	closed := make(chan struct{})

	go func() { w.Close(); close(closed) }()

	select {
	case <-closed:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("Close waited for the busy worker")
	}

	close(release)

	select {
	case <-w.done:
	case <-time.After(20 * time.Second):
		t.Fatal("the worker did not stop after Close")
	}
}

// TestChartWorkerCatchesUpAfterAWakeDuringABuild: a relayout submitted
// while a job builds leaves a wake-up behind; the catch-up that follows
// must not take it for a reason to stop.
func TestChartWorkerCatchesUpAfterAWakeDuringABuild(t *testing.T) {
	a, b, gb, pb := cutPanes(t)

	b.mu.Lock()
	shown := b.shown
	b.mu.Unlock()

	b.w.Submit(job(2, gb, &pb))
	waitUntil(t, "the worker to start job 2", func() bool { // a million rows to build
		b.w.mu.Lock()
		defer b.w.mu.Unlock()

		return b.w.pending == nil
	})
	b.w.Submit(ChartJob{Gen: 3, Relayout: shown, Columns: 700})

	for got := 0; got < 2; {
		r := b.next(t)
		if r.Gen == 2 && r.Cancelled() {
			t.Fatal("job 2 was cancelled by the relayout")
		}

		if r.Gen == 2 || r.Gen == 3 {
			got++
		}
	}

	b.waitCatchUp(t)
	a.close()

	if r, ok := b.waitWhole(t, 20*time.Second); !ok || r.Gen != 2 {
		t.Fatalf("no whole chart after the other window closed: gen %d, %d rows", r.Gen, r.Chart.Rows.Charted)
	}
}

// closingStore serves rows until it is closed (its run was replaced).
type closingStore struct {
	m      results.MemoryStore
	closed atomic.Bool
}

func (s *closingStore) Load(ci int) ([][]any, error) {
	if s.closed.Load() {
		return nil, results.ErrClosed
	}

	return s.m.Load(ci)
}

// TestChartWorkerChartsTheRowsOfAClosedRun: the chart shown stays
// interactive while the next run has no rows; a picks change over the
// same columns rebuilds it from the rows already read, though its run
// closed. Picks that need other columns cannot, and end cancelled.
func TestChartWorkerChartsTheRowsOfAClosedRun(t *testing.T) {
	st := &closingStore{}
	g := results.NewGrid([]results.Field{{Name: "x", Type: results.TypeString}, {Name: "y", Type: results.TypeInt64}, {Name: "z", Type: results.TypeInt64}}, st)

	rows := make([][]any, 0, 100)
	for i := range 100 {
		rows = append(rows, []any{strconv.Itoa(i % 5), int64(i), int64(2 * i)})
	}

	results.AppendRows(g, &st.m, rows)
	g.Finish(nil)

	p := newChartPane()
	defer p.close()

	pk := chartdata.Picks{Kind: chartdata.Bar, X: "x", Y: []string{"y"}}
	p.w.Submit(job(1, g, &pk))

	if r := p.show(t); r.Chart.Rows.Charted != 100 {
		t.Fatalf("first build: %d rows", r.Chart.Rows.Charted)
	}

	// The run gets 50 more rows the chart has not read, then closes.
	more := make([][]any, 0, 50)
	for i := range 50 {
		more = append(more, []any{strconv.Itoa(i % 5), int64(i), int64(2 * i)})
	}

	results.AppendRows(g, &st.m, more)
	st.closed.Store(true)

	pk.Agg = chartdata.Max
	p.w.Submit(job(2, g, &pk))

	if r := p.next(t); r.Chart == nil || r.Chart.Rows.Charted != 100 || r.Err != nil {
		t.Fatalf("picks change on a closed run: chart %v, err %v", r.Chart != nil, r.Err)
	}

	// Control: another Y needs a new table, which the closed run cannot fill.
	other := chartdata.Picks{Kind: chartdata.Bar, X: "x", Y: []string{"z"}}
	p.w.Submit(job(3, g, &other))

	if r := p.next(t); r.Chart != nil || !r.Cancelled() {
		t.Fatalf("new columns on a closed run: chart %v, err %v", r.Chart != nil, r.Err)
	}
}

// TestChartWorkerStaleWakeKeepsWaiting: a wake-up with nothing behind it
// (a token left by a Submit or Cancel the worker had already acted on)
// makes the waiting catch-up ask again, not give up.
func TestChartWorkerStaleWakeKeepsWaiting(t *testing.T) {
	a, b, _, _ := cutPanes(t)

	waits := b.w.catchUpWaits.Load()
	b.w.wake()
	waitUntil(t, "the catch-up to wait again after the stale wake-up", func() bool { return b.w.catchUpWaits.Load() > waits })
	a.close()

	if r, ok := b.waitWhole(t, 20*time.Second); !ok {
		t.Fatalf("no catch-up after a stale wake-up: %d rows", r.Chart.Rows.Charted)
	}
}

// TestChartWorkerSummarizesHeatmaps: a heatmap's result carries the
// statistics of its cells, from a build and from a catch-up; a line's
// does not.
func TestChartWorkerSummarizesHeatmaps(t *testing.T) {
	check := func(t *testing.T, r ChartResult) {
		t.Helper()

		want, ok := colorscale.Summarize(r.Chart.HeatValues())
		if !ok || !r.HeatOK || r.Heat != want {
			t.Fatalf("heat %+v (ok %v), want %+v", r.Heat, r.HeatOK, want)
		}

		if want.Count != len(r.Chart.Series)*len(r.Chart.Groups) {
			t.Fatalf("%d cells summarized, %d × %d drawn", want.Count, len(r.Chart.Series), len(r.Chart.Groups))
		}
	}

	t.Run("build", func(t *testing.T) {
		p := newChartPane()
		defer p.close()

		g, picks := lineGrid(400, 3)
		picks.Kind = chartdata.Heatmap
		p.w.Submit(job(1, g, &picks))
		check(t, p.next(t))

		// Control: a line has no cell statistics.
		picks.Kind = chartdata.Line
		p.w.Submit(job(2, g, &picks))

		if r := p.next(t); r.HeatOK || r.Heat.Count != 0 {
			t.Fatalf("line: heat %+v (ok %v)", r.Heat, r.HeatOK)
		}
	})

	t.Run("catch-up", func(t *testing.T) {
		a, b, gb, pb := cutPanes(t)

		pb.Kind = chartdata.Heatmap
		b.w.Submit(job(2, gb, &pb))

		if r := b.show(t); !r.Chart.Rows.MemoryCut {
			t.Fatal("heatmap not cut by memory")
		}

		b.waitCatchUp(t)
		a.close()

		r, ok := b.waitWhole(t, 20*time.Second)
		if !ok {
			t.Fatal("no whole heatmap after the other window closed")
		}

		check(t, r)
	})
}
