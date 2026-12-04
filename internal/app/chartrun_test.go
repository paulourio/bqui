package app

import (
	"testing"
	"time"
)

// chartSim drives a ChartRun like the pane does: it honours After with
// one timer, runs each build for buildTime, then reports BuildDone.
type chartSim struct {
	t         *testing.T
	r         ChartRun
	now       time.Time
	tickAt    time.Time // zero: no timer
	buildEnd  time.Time // zero: no build running
	buildGen  int
	starts    []time.Time
	relayouts int
	clears    int
	touches   int
	drops     int
	accepted  []int
	buildTime time.Duration
}

func newChartSim(t *testing.T, buildTime time.Duration) *chartSim {
	return &chartSim{t: t, now: time.Unix(1_700_000_000, 0), buildTime: buildTime}
}

// apply executes a step.
func (s *chartSim) apply(st ChartStep) {
	s.t.Helper()

	if st.Build && st.Relayout {
		s.t.Fatal("a step both builds and relays out")
	}

	if st.Build || st.Relayout {
		if !s.buildEnd.IsZero() {
			s.t.Fatalf("build %d started while build %d runs", st.Gen, s.buildGen)
		}

		s.buildEnd, s.buildGen = s.now.Add(s.buildTime), st.Gen

		if st.Build {
			s.starts = append(s.starts, s.now)
		} else {
			s.relayouts++
		}
	}

	if st.Clear {
		s.clears++
	}

	if st.Touch {
		s.touches++
	}

	if st.Drop {
		s.drops++
	}

	if st.After > 0 {
		if at := s.now.Add(st.After); s.tickAt.IsZero() || at.Before(s.tickAt) {
			s.tickAt = at
		}
	}
}

// advance moves the clock to at, firing the timer and build ends in
// order.
func (s *chartSim) advance(at time.Time) {
	for {
		next := at
		if !s.tickAt.IsZero() && s.tickAt.Before(next) {
			next = s.tickAt
		}

		if !s.buildEnd.IsZero() && s.buildEnd.Before(next) {
			next = s.buildEnd
		}

		s.now = next

		switch {
		case !s.buildEnd.IsZero() && !s.buildEnd.After(s.now):
			s.buildEnd = time.Time{}
			ok, st := s.r.BuildDone(s.buildGen, s.now)

			if ok {
				s.accepted = append(s.accepted, s.buildGen)
			}

			s.apply(st)
		case !s.tickAt.IsZero() && !s.tickAt.After(s.now):
			s.tickAt = time.Time{}
			s.apply(s.r.Tick(s.now))
		default:
			return
		}
	}
}

func (s *chartSim) after(d time.Duration) { s.advance(s.now.Add(d)) }

// maxStartsPerSecond is the most build starts in any half-open window
// [t, t+1s).
func maxStartsPerSecond(starts []time.Time) int {
	best := 0

	for i, a := range starts {
		n := 0

		for _, b := range starts[i:] {
			if b.Sub(a) < time.Second {
				n++
			}
		}

		best = max(best, n)
	}

	return best
}

// load simulates run 1, whose grid grows by 1,000 rows every 150 ms for d,
// then finishes.
func (s *chartSim) load(d time.Duration) {
	const run = 1

	s.apply(s.r.Show(run, false, s.now))

	var rows int64

	for elapsed := time.Duration(0); elapsed < d; elapsed += 150 * time.Millisecond {
		rows += 1000
		s.apply(s.r.Update(run, ChartLoading, rows, s.now))
		s.after(150 * time.Millisecond)
	}

	s.apply(s.r.Update(run, ChartDone, rows, s.now))
	s.after(2 * time.Second)
}

func TestChartRunThrottlesWhileLoading(t *testing.T) {
	s := newChartSim(t, 80*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(10 * time.Second)

	if n := maxStartsPerSecond(s.starts); n > 2 {
		t.Fatalf("%d build starts in one second (starts %v)", n, len(s.starts))
	}

	// Control: it does redraw while loading, at least once a second.
	for i := 1; i < len(s.starts); i++ {
		if gap := s.starts[i].Sub(s.starts[i-1]); gap > time.Second {
			t.Fatalf("%v between builds %d and %d", gap, i-1, i)
		}
	}

	if len(s.starts) < 10 {
		t.Fatalf("only %d builds over a 10 s load", len(s.starts))
	}

	if s.touches != 1 {
		t.Fatalf("%d touches, want 1 after the final build", s.touches)
	}

	if last := s.accepted[len(s.accepted)-1]; last != s.r.Shown() || s.r.Running() {
		t.Fatalf("last accepted %d, shown %d, running %v", last, s.r.Shown(), s.r.Running())
	}
}

// TestChartRunSlowBuildsStayOneAtATime: builds slower than the throttle
// run back to back, never two at once (apply fails on overlap).
func TestChartRunSlowBuildsStayOneAtATime(t *testing.T) {
	s := newChartSim(t, 1300*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(6 * time.Second)

	if len(s.starts) < 4 || maxStartsPerSecond(s.starts) > 1 {
		t.Fatalf("%d starts, %d in one second", len(s.starts), maxStartsPerSecond(s.starts))
	}
}

func TestChartRunHiddenBuildsOnShow(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.load(3 * time.Second) // hidden throughout

	if len(s.starts) != 0 {
		t.Fatalf("%d builds while hidden", len(s.starts))
	}

	s.apply(s.r.Visible(true, s.now))
	s.after(time.Second)

	if len(s.starts) != 1 || s.touches != 1 {
		t.Fatalf("on show: %d builds, %d touches; want 1 and 1", len(s.starts), s.touches)
	}

	// Hiding again and showing with nothing new builds nothing.
	s.apply(s.r.Visible(false, s.now))
	s.apply(s.r.Visible(true, s.now))
	s.after(time.Second)

	if len(s.starts) != 1 {
		t.Fatalf("%d builds after showing an unchanged chart", len(s.starts))
	}
}

func TestChartRunNewRunKeepsChartUntilRows(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(time.Second)

	shown, n := s.r.Shown(), len(s.starts)

	s.apply(s.r.Show(2, false, s.now))
	s.apply(s.r.Update(2, ChartLoading, 0, s.now))
	s.after(time.Second)

	if !s.r.Running() || s.r.Shown() != shown || len(s.starts) != n || s.clears != 0 {
		t.Fatalf("before rows: running %v, shown %d (was %d), builds %d (was %d), clears %d",
			s.r.Running(), s.r.Shown(), shown, len(s.starts), n, s.clears)
	}

	s.apply(s.r.Update(2, ChartLoading, 10, s.now))
	s.after(time.Second)

	if s.r.Shown() == shown || len(s.starts) != n+1 {
		t.Fatalf("first rows did not switch the chart: shown %d, builds %d", s.r.Shown(), len(s.starts))
	}

	// Updates of the old run are ignored.
	s.apply(s.r.Update(1, ChartFailed, 0, s.now))

	if s.clears != 0 {
		t.Fatal("an old run's failure cleared the chart")
	}
}

func TestChartRunFailureClears(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(time.Second)
	s.apply(s.r.Show(2, false, s.now))
	s.apply(s.r.Update(2, ChartFailed, 0, s.now))

	if s.clears != 1 || s.r.Running() || s.r.Shown() != 0 {
		t.Fatalf("clears %d, running %v, shown %d", s.clears, s.r.Running(), s.r.Shown())
	}

	if st := s.r.Resized(s.now); st.After != 0 {
		t.Fatal("a cleared chart waits to relayout")
	}
}

// TestChartRunStaleBuildDropped: a build of the old run, still running
// when a new run shows rows, is not accepted.
func TestChartRunStaleBuildDropped(t *testing.T) {
	s := newChartSim(t, 400*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.apply(s.r.Show(1, false, s.now))
	s.apply(s.r.Update(1, ChartDone, 100, s.now)) // build 1 starts
	s.after(100 * time.Millisecond)
	s.apply(s.r.Show(2, false, s.now))
	s.apply(s.r.Update(2, ChartDone, 50, s.now)) // waits for build 1
	s.after(2 * time.Second)

	if len(s.accepted) != 1 || s.accepted[0] != 2 || s.r.Shown() != 2 {
		t.Fatalf("accepted %v, shown %d; want only build 2", s.accepted, s.r.Shown())
	}

	// Control: a build of the shown run is accepted.
	s.apply(s.r.PicksChanged(s.now))
	s.after(time.Second)

	if s.r.Shown() != 3 {
		t.Fatalf("shown %d after a picks change, want 3", s.r.Shown())
	}
}

// TestChartRunPicksDuringBuild: changes of picks during a build queue one
// rebuild, not one each, and the build in flight is dropped.
func TestChartRunPicksDuringBuild(t *testing.T) {
	s := newChartSim(t, 300*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.apply(s.r.Show(1, false, s.now))
	s.apply(s.r.Update(1, ChartDone, 100, s.now))
	s.after(50 * time.Millisecond)

	for range 5 {
		s.apply(s.r.PicksChanged(s.now))
		s.after(10 * time.Millisecond)
	}

	s.after(2 * time.Second)

	if len(s.starts) != 2 || len(s.accepted) != 1 || s.accepted[0] != 2 {
		t.Fatalf("starts %d, accepted %v; want 2 starts, only the rebuild accepted", len(s.starts), s.accepted)
	}

	// A picks change skips the throttle: one 350 ms after the last start
	// (its build done) starts at once.
	s.apply(s.r.PicksChanged(s.now))
	s.after(350 * time.Millisecond)

	at, n := s.now, len(s.starts)
	s.apply(s.r.PicksChanged(s.now))

	if len(s.starts) != n+1 || s.starts[n] != at {
		t.Fatal("a picks change waited for the throttle")
	}
}

func TestChartRunWaitsForPicks(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.apply(s.r.Show(1, true, s.now))
	s.apply(s.r.Update(1, ChartDone, 100, s.now))
	s.after(300 * time.Millisecond)

	if len(s.starts) != 0 {
		t.Fatal("built before the stored picks loaded")
	}

	s.apply(s.r.PicksLoaded(true, s.now))

	if len(s.starts) != 1 {
		t.Fatalf("%d builds once the picks loaded", len(s.starts))
	}

	// Picks that never load: the automatic chart after ChartPicksWait.
	s.after(time.Second)
	s.apply(s.r.Show(2, true, s.now))
	start := s.now
	s.apply(s.r.Update(2, ChartDone, 100, s.now))
	s.after(3 * time.Second)

	if len(s.starts) != 2 || s.starts[1].Sub(start) != ChartPicksWait {
		t.Fatalf("starts %v; want one at +%v", s.starts, ChartPicksWait)
	}
}

func TestChartRunResizeRelayouts(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(time.Second)

	n := len(s.starts)

	for range 10 { // a live resize: one relayout after it settles
		s.apply(s.r.Resized(s.now))
		s.after(30 * time.Millisecond)
	}

	s.after(time.Second)

	if s.relayouts != 1 || len(s.starts) != n {
		t.Fatalf("%d relayouts and %d new builds; want 1 and 0", s.relayouts, len(s.starts)-n)
	}
}

func TestChartRunCatchUp(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(time.Second)

	gen := s.r.Shown()
	if !s.r.CatchUp(gen) || s.r.CatchUp(gen-1) || s.r.CatchUp(0) {
		t.Fatal("catch-up acceptance")
	}

	s.apply(s.r.Show(2, false, s.now))
	s.apply(s.r.Update(2, ChartFailed, 0, s.now))

	if s.r.CatchUp(gen) {
		t.Fatal("catch-up of a cleared chart accepted")
	}
}

// TestChartRunDropsAHiddenChart: a chart hidden for ChartHiddenRelease
// is dropped and built again on show; one shown again sooner (the
// control) is kept.
func TestChartRunDropsAHiddenChart(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(time.Second)

	s.apply(s.r.Visible(false, s.now))
	s.after(ChartHiddenRelease - time.Second)
	s.apply(s.r.Visible(true, s.now))

	if s.drops != 0 || s.r.Shown() == 0 {
		t.Fatalf("shown again before the release: %d drops, shown %d", s.drops, s.r.Shown())
	}

	n := len(s.starts)

	s.apply(s.r.Visible(false, s.now))
	s.after(ChartHiddenRelease + time.Second)

	if s.drops != 1 || s.r.Shown() != 0 || len(s.starts) != n {
		t.Fatalf("hidden past the release: %d drops, shown %d, %d builds", s.drops, s.r.Shown(), len(s.starts)-n)
	}

	s.apply(s.r.Visible(true, s.now))
	s.after(time.Second)

	if len(s.starts) != n+1 || s.r.Shown() == 0 {
		t.Fatalf("on show after the drop: %d builds, shown %d", len(s.starts)-n, s.r.Shown())
	}
}

// TestChartRunHiddenAcrossOtherTabs: moving between other tabs tells
// the run again that its tab is hidden; the chart is still dropped
// ChartHiddenRelease after the tab was first hidden.
func TestChartRunHiddenAcrossOtherTabs(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(time.Second)

	s.apply(s.r.Visible(false, s.now))

	for range 3 { // three other tabs, 20 s apart
		s.after(20 * time.Second)
		s.apply(s.r.Visible(false, s.now))
	}

	s.after(ChartHiddenRelease - 60*time.Second + time.Second)

	if s.drops != 1 || s.r.Shown() != 0 {
		t.Fatalf("hidden for %v across other tabs: %d drops", ChartHiddenRelease+time.Second, s.drops)
	}
}

// TestChartRunPicksBeforeTheNewRows: while a new run has no rows, the
// chart still shown is rebuilt for a picks change (it stays fully
// interactive); with nothing shown, there is nothing to rebuild.
func TestChartRunPicksBeforeTheNewRows(t *testing.T) {
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Visible(true, s.now))
	s.load(time.Second)

	n := len(s.starts)

	s.apply(s.r.Show(2, false, s.now))
	s.apply(s.r.Update(2, ChartLoading, 0, s.now))
	s.apply(s.r.PicksChanged(s.now))
	s.after(time.Second)

	if len(s.starts) != n+1 || len(s.accepted) == 0 || s.accepted[len(s.accepted)-1] != s.r.Shown() {
		t.Fatalf("picks change before rows: %d builds, accepted %v, shown %d", len(s.starts)-n, s.accepted, s.r.Shown())
	}

	// Control: after a failure nothing is shown, so nothing rebuilds.
	s.apply(s.r.Update(2, ChartFailed, 0, s.now))
	s.apply(s.r.Show(3, false, s.now))
	s.apply(s.r.PicksChanged(s.now))
	s.after(time.Second)

	if len(s.starts) != n+1 {
		t.Fatalf("built %d times with no chart and no rows", len(s.starts)-n-1)
	}
}

// TestChartRunClearSuppressesPhantomBuildAndStaleCompletion verifies P1-01:
// (1) a hidden run's pending build does not fire as a phantom nil-grid build
// when the pane becomes visible after Clear; (2) an in-flight build started
// before Clear is rejected on completion; (3) a new run after Clear builds.
func TestChartRunClearSuppressesPhantomBuildAndStaleCompletion(t *testing.T) {
	// Case 1: hidden run finishes (want == true), Clear runs, then tab shows.
	s := newChartSim(t, 50*time.Millisecond)
	s.apply(s.r.Show(1, false, s.now))
	s.apply(s.r.Update(1, ChartDone, 100, s.now)) // hidden: sets want = true

	s.r.Clear()
	s.apply(s.r.Visible(true, s.now))
	s.after(time.Second)

	if len(s.starts) != 0 || s.r.Shown() != 0 || !s.r.Idle() || s.r.Running() {
		t.Fatalf("after hidden Clear+Visible: starts=%d shown=%d idle=%v running=%v",
			len(s.starts), s.r.Shown(), s.r.Idle(), s.r.Running())
	}

	// PicksChanged, Resized, and old-run updates after Clear stay idle.
	s.apply(s.r.PicksChanged(s.now))
	s.apply(s.r.Resized(s.now))
	s.apply(s.r.Update(1, ChartDone, 200, s.now))
	s.after(time.Second)

	if len(s.starts) != 0 || s.relayouts != 0 || s.r.Shown() != 0 {
		t.Fatalf("events after Clear triggered work: starts=%d relayouts=%d shown=%d",
			len(s.starts), s.relayouts, s.r.Shown())
	}

	// Case 2: Clear while a build is in flight rejects its stale completion.
	s2 := newChartSim(t, 300*time.Millisecond)
	s2.apply(s2.r.Visible(true, s2.now))
	s2.apply(s2.r.Show(10, false, s2.now))
	s2.apply(s2.r.Update(10, ChartDone, 50, s2.now)) // build 1 starts
	s2.after(100 * time.Millisecond)

	s2.r.Clear()
	s2.after(time.Second) // build 1 finishes and must be rejected

	if len(s2.accepted) != 0 || s2.r.Shown() != 0 || s2.touches != 0 || !s2.r.Idle() {
		t.Fatalf("stale build after Clear: accepted=%v shown=%d touches=%d idle=%v",
			s2.accepted, s2.r.Shown(), s2.touches, s2.r.Idle())
	}

	// Control: a new run after Clear builds and is accepted normally.
	s2.apply(s2.r.Show(11, false, s2.now))
	s2.apply(s2.r.Update(11, ChartDone, 25, s2.now))
	s2.after(time.Second)

	if len(s2.accepted) != 1 || s2.r.Shown() == 0 || s2.touches != 1 {
		t.Fatalf("new run after Clear: accepted=%v shown=%d touches=%d",
			s2.accepted, s2.r.Shown(), s2.touches)
	}
}
