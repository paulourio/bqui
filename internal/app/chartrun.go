package app

import "time"

// Timing of the Chart tab's builds (SPEC: while rows load, redraw at most
// twice a second, and only while the tab is visible).
const (
	// ChartBuildEvery is the least time between two build starts while the
	// result loads; a change of picks builds at once.
	ChartBuildEvery = 500 * time.Millisecond
	// ChartResizeDelay debounces relayouts while the pane resizes.
	ChartResizeDelay = 100 * time.Millisecond
	// ChartPicksWait is how long the first build of a run waits for the
	// stored picks to load before it draws the automatic choice.
	ChartPicksWait = time.Second
	// ChartHiddenRelease is how long the tab stays hidden before its chart
	// and rows go back to the shared chart budget (rebuilt on show).
	ChartHiddenRelease = time.Minute
)

// ChartPhase is what a run update says about the run the chart shows.
type ChartPhase uint8

// Run phases for ChartRun.Update.
const (
	ChartLoading ChartPhase = iota // running, or rows still arriving
	ChartDone                      // finished or cancelled: its rows are final unless the grid asks for more
	ChartFailed                    // failed: the chart is cleared like the grid
)

// ChartStep is what the pane does after an event. Steps are independent:
// a pane applies every field that is set.
type ChartStep struct {
	// Build starts a full build of generation Gen (read the new rows,
	// aggregate, lay out lines); Relayout only lays out the shown chart's
	// lines again for a new width. At most one is set.
	Build, Relayout bool
	Gen             int
	// Clear drops the drawn chart: the run failed. The picks are kept.
	Clear bool
	// Touch marks the stored picks used: the run's final build is in.
	Touch bool
	// Drop releases the chart and the worker's rows: the tab stayed hidden
	// for ChartHiddenRelease. The chart is built again on show.
	Drop bool
	// After, when positive, asks for Tick this long from now: a build or
	// relayout waits for the throttle, the picks or the resize debounce.
	After time.Duration
}

// ChartRun decides when the Chart tab builds, from the events of the run
// it shows (SPEC "Picks vs. a new result"). It is a pure state machine:
// the pane passes the time in and executes the steps it returns. A new
// run keeps the drawn chart until the run's first rows arrive; while rows
// load, builds start at most every ChartBuildEvery and only while the tab
// is visible; one build runs at a time and builds of an older run or of
// older picks are dropped when they finish. The zero value is ready; it
// starts hidden with no run.
type ChartRun struct {
	run     int
	running bool
	visible bool
	rows    int64 // rows of the newest update
	final   bool  // the run finished (done or cancelled)
	touched bool  // the final build of this run was accepted

	// epoch changes with the run, the picks and a failure: a build started
	// in an older epoch is stale when it finishes.
	epoch int
	gen   int // newest build generation started

	building      bool
	buildEpoch    int
	buildFinal    bool
	buildRelayout bool
	started       time.Time // newest full build start
	want, urgent  bool      // a full build is wanted; it skips the throttle
	relayout      bool      // a relayout is wanted
	resizeAt      time.Time // zero: no resize pending
	loading       bool      // stored picks are loading
	loadBy        time.Time
	shownGen      int       // generation of the chart on screen (0: none)
	hiddenAt      time.Time // when the tab was hidden (zero: shown)
	builds        int
}

// Show switches to run. The drawn chart stays until the run's first rows
// build a new one. loadingPicks holds the first build back until
// PicksLoaded, or for ChartPicksWait at most.
func (r *ChartRun) Show(run int, loadingPicks bool, now time.Time) ChartStep {
	r.run, r.running, r.rows, r.final, r.touched = run, true, 0, false, false
	r.epoch++
	r.want, r.urgent, r.relayout = false, false, false
	r.loading, r.loadBy = loadingPicks, now.Add(ChartPicksWait)

	return ChartStep{}
}

// Clear forgets the shown run and its chart: any build in flight is
// rejected when it finishes, and nothing builds until a new run shows.
func (r *ChartRun) Clear() {
	r.run, r.running, r.rows, r.final, r.touched = 0, false, 0, false, false
	r.epoch++
	r.want, r.urgent, r.relayout, r.loading = false, false, false, false
	r.resizeAt, r.loadBy, r.shownGen = time.Time{}, time.Time{}, 0
}

// Update reports the state of run: its phase and the rows its grid holds.
// Updates of another run than the one shown are ignored.
func (r *ChartRun) Update(run int, phase ChartPhase, rows int64, now time.Time) ChartStep {
	if run != r.run {
		return ChartStep{}
	}

	switch phase {
	case ChartFailed:
		r.running, r.final, r.rows = false, false, 0
		r.want, r.urgent, r.relayout = false, false, false
		r.epoch++
		r.shownGen = 0

		return ChartStep{Clear: true}
	case ChartDone:
		r.running = false
		if !r.final || rows != r.rows {
			r.final, r.want = true, true // the final build, even of no rows (its message)
		}
	case ChartLoading:
		if rows > r.rows {
			r.want = true
		}
	}

	r.rows = rows

	return r.try(now)
}

// Running reports whether the run shown is still running (the toolbar's
// "Running…").
func (r *ChartRun) Running() bool { return r.running }

// Visible reports whether the Chart tab is shown; a hidden tab builds
// nothing, and its newest state builds once it shows.
//
// A chart hidden for ChartHiddenRelease is dropped (ChartStep.Drop), so
// its share of the budget serves the other windows' charts; it is built
// again when the tab shows. The time counts from when the tab was
// hidden: being told again that it is hidden (the user moving between
// other tabs) does not restart it.
func (r *ChartRun) Visible(v bool, now time.Time) ChartStep {
	was := r.visible
	r.visible = v

	if !v {
		if was || r.hiddenAt.IsZero() {
			r.hiddenAt = now
		}

		if r.shownGen == 0 {
			return ChartStep{}
		}

		return ChartStep{After: ChartHiddenRelease}
	}

	r.hiddenAt = time.Time{}

	return r.try(now)
}

// PicksChanged reports that the user changed the picks: a build starts at
// once (or right after the one running, whose result is dropped).
func (r *ChartRun) PicksChanged(now time.Time) ChartStep {
	r.epoch++
	r.loading = false

	// A chart still shown while the next run has no rows is rebuilt too:
	// it stays interactive until the new rows arrive.
	if r.rows > 0 || r.final || r.shownGen != 0 {
		r.want, r.urgent = true, true
	}

	return r.try(now)
}

// PicksLoaded reports that the stored picks arrived; changed says they
// differ from the picks the pane resolved before (a build in flight is
// then stale and one more starts).
func (r *ChartRun) PicksLoaded(changed bool, now time.Time) ChartStep {
	r.loading = false

	if changed {
		return r.PicksChanged(now)
	}

	return r.try(now)
}

// Resized reports that the plot changed width: the shown chart's lines
// are laid out again once the size holds for ChartResizeDelay.
func (r *ChartRun) Resized(now time.Time) ChartStep {
	if r.shownGen == 0 {
		return ChartStep{}
	}

	r.resizeAt = now.Add(ChartResizeDelay)

	return ChartStep{After: ChartResizeDelay}
}

// Tick runs what was waiting (a throttled build, the picks wait, a
// resize).
func (r *ChartRun) Tick(now time.Time) ChartStep {
	if !r.resizeAt.IsZero() && !now.Before(r.resizeAt) {
		r.resizeAt = time.Time{}
		r.relayout = r.shownGen != 0
	}

	if !r.visible && r.shownGen != 0 && !r.hiddenAt.IsZero() && !now.Before(r.hiddenAt.Add(ChartHiddenRelease)) {
		r.shownGen, r.relayout = 0, false
		r.epoch++ // a build in flight is for the dropped chart
		r.want = r.rows > 0 || r.final

		return ChartStep{Drop: true}
	}

	step := r.try(now)
	if !r.resizeAt.IsZero() {
		step.After = sooner(step.After, r.resizeAt.Sub(now))
	}

	if !r.visible && r.shownGen != 0 && !r.hiddenAt.IsZero() {
		step.After = sooner(step.After, r.hiddenAt.Add(ChartHiddenRelease).Sub(now))
	}

	return step
}

// sooner is the earlier of two waits, a zero one meaning none.
func sooner(a, b time.Duration) time.Duration {
	if a == 0 || b < a {
		return b
	}

	return a
}

// BuildDone reports that build gen finished. accept says whether to show
// its result: false for a build of an older run or older picks (release
// it). The step may start the next build.
func (r *ChartRun) BuildDone(gen int, now time.Time) (accept bool, step ChartStep) {
	if !r.building || gen != r.gen {
		return false, r.try(now)
	}

	r.building = false
	accept = r.buildEpoch == r.epoch

	if accept && !r.buildRelayout {
		r.shownGen = gen

		if r.buildFinal && !r.touched {
			r.touched = true
			step.Touch = true
		}
	}

	next := r.try(now)
	next.Touch = step.Touch

	return accept, next
}

// CatchUp reports whether a catch-up rebuild of build gen (the chart cut
// by memory, rebuilt once memory was freed) replaces the chart shown.
func (r *ChartRun) CatchUp(gen int) bool { return gen != 0 && gen == r.shownGen }

// Builds counts the full builds started (smoke checks).
func (r *ChartRun) Builds() int { return r.builds }

// Idle reports that no build runs or waits (smoke checks: the chart on
// screen is the newest).
func (r *ChartRun) Idle() bool { return !r.building && !r.want && !r.relayout && r.resizeAt.IsZero() }

// Shown is the generation of the chart on screen (0: none).
func (r *ChartRun) Shown() int { return r.shownGen }

// try starts the wanted build when nothing holds it back.
func (r *ChartRun) try(now time.Time) ChartStep {
	if (!r.want && !r.relayout) || !r.visible || r.building {
		return ChartStep{}
	}

	if !r.want { // a relayout of the shown chart only
		r.relayout = false

		return r.start(true)
	}

	if r.loading {
		if wait := r.loadBy.Sub(now); wait > 0 {
			return ChartStep{After: wait}
		}

		r.loading = false
	}

	if !r.urgent && !r.started.IsZero() {
		if wait := r.started.Add(ChartBuildEvery).Sub(now); wait > 0 {
			return ChartStep{After: wait}
		}
	}

	r.want, r.urgent, r.relayout = false, false, false
	r.started = now
	r.builds++

	return r.start(false)
}

func (r *ChartRun) start(relayout bool) ChartStep {
	r.gen++
	r.building, r.buildEpoch, r.buildFinal, r.buildRelayout = true, r.epoch, !r.running, relayout

	if relayout {
		return ChartStep{Relayout: true, Gen: r.gen}
	}

	return ChartStep{Build: true, Gen: r.gen}
}
