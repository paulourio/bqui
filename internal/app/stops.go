package app

import (
	"context"
	"slices"
	"sync"
)

// StopTracker counts the runs whose stop is not yet known to BigQuery: a
// stopped query still winding down, a jobs.query request left running to
// learn the job (bq.QueryRequest.OnDetached), and a jobs.cancel call in
// flight (Run.cancelJob). Quitting waits for it (Wait) so a stopped job
// is not left running and billed. Each entry is a run and goes away within
// a bound (the request's abandonedQueryWait, the cancel's cancelTimeout),
// so it holds at most the runs that exist.
type StopTracker struct {
	mu    sync.Mutex
	holds map[*Run]int
	idle  chan struct{} // closed when holds empties; nil while empty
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
