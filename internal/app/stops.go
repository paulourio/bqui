package app

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// ErrQuitting fails a run started after the quit began stopping runs
// (StopTracker.BeginQuit): it would outlive the quit.
var ErrQuitting = errors.New("bqui is quitting: the query was not started")

// StopTracker counts the runs whose stop is not yet known to BigQuery: a
// stopped query still winding down, a jobs.query request left running to
// learn the job (bq.QueryRequest.OnDetached), and a jobs.cancel call in
// flight (Run.cancelJob). Quitting waits for it (Wait) so a stopped job
// is not left running and billed. Each entry is a run and goes away within
// a bound (the request's abandonedQueryWait, the cancel's cancelTimeout),
// so it holds at most the runs that exist.
//
// It also knows every run not yet finished of the runners that share it
// (StopAll), and refuses new runs once a quit began (BeginQuit).
type StopTracker struct {
	mu       sync.Mutex
	holds    map[*Run]int
	idle     chan struct{}     // closed when holds empties; nil while empty
	live     map[*Run]struct{} // runs not yet finished
	quitting bool
}

// admit records r as live, or reports false once a quit began.
func (t *StopTracker) admit(r *Run) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.quitting {
		return false
	}

	if t.live == nil {
		t.live = make(map[*Run]struct{})
	}

	t.live[r] = struct{}{}

	return true
}

// retire forgets r, which finished.
func (t *StopTracker) retire(r *Run) {
	t.mu.Lock()
	delete(t.live, r)
	t.mu.Unlock()
}

// liveRuns returns the runs not yet finished, of rn only when rn is set.
func (t *StopTracker) liveRuns(rn *Runner) []*Run {
	t.mu.Lock()
	defer t.mu.Unlock()

	runs := make([]*Run, 0, len(t.live))
	for r := range t.live {
		if rn == nil || r.runner == rn {
			runs = append(runs, r)
		}
	}

	return runs
}

func (t *StopTracker) stopRuns(rn *Runner) {
	for _, r := range t.liveRuns(rn) {
		r.Cancel()
	}
}

// StopAll stops every run not yet finished of every runner sharing the
// tracker; their stops then count in Pending.
func (t *StopTracker) StopAll() { t.stopRuns(nil) }

// BeginQuit refuses every run started from now on (it fails with
// ErrQuitting) and stops every run still going (StopAll). A quit cannot
// be taken back: the tracker refuses runs for good.
func (t *StopTracker) BeginQuit() {
	t.mu.Lock()
	t.quitting = true
	t.mu.Unlock()

	t.StopAll()
}

// processStops is the tracker of runners whose options name none: every
// window's runner, so a quit waits for the stops of windows already
// closed too.
var processStops StopTracker

// ProcessStops returns the tracker every Runner shares unless its options
// name another (RunnerOptions.Stops).
func ProcessStops() *StopTracker { return &processStops }

// Pending returns how many runs still have a stop under way.
func (t *StopTracker) Pending() int {
	t.mu.Lock()
	defer t.mu.Unlock()

	return len(t.holds)
}

// Wait returns nil once no stop is under way, or ctx's error first.
func (t *StopTracker) Wait(ctx context.Context) error {
	t.mu.Lock()
	idle := t.idle
	t.mu.Unlock()

	if idle == nil {
		return nil
	}

	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// hold records a stop under way for r until the returned release runs
// (once; later calls do nothing).
func (t *StopTracker) hold(r *Run) (release func()) {
	t.mu.Lock()
	if t.holds == nil {
		t.holds = make(map[*Run]int)
	}

	if len(t.holds) == 0 {
		t.idle = make(chan struct{})
	}

	t.holds[r]++
	t.mu.Unlock()

	var once sync.Once

	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()

			if t.holds[r]--; t.holds[r] == 0 {
				delete(t.holds, r)
			}

			if len(t.holds) == 0 {
				close(t.idle)
				t.idle = nil
			}
		})
	}
}

// holdUntil holds a stop for r until done closes.
func (t *StopTracker) holdUntil(r *Run, done <-chan struct{}) {
	release := t.hold(r)

	go func() {
		<-done
		release()
	}()
}

// Jobs returns the IDs of the jobs whose stop is under way, as far as
// BigQuery has named them, for a quit that cannot wait (a log line).
func (t *StopTracker) Jobs() []string {
	t.mu.Lock()
	runs := make([]*Run, 0, len(t.holds))
	for r := range t.holds {
		runs = append(runs, r)
	}
	t.mu.Unlock()

	var ids []string

	for _, r := range runs {
		if job := r.Snapshot().Job; job != nil {
			ids = append(ids, job.JobID)
		}
	}

	slices.Sort(ids)

	return ids
}
