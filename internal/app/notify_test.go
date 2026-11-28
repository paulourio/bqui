package app

import (
	"sync"
	"testing"
	"time"
)

// The last update of a burst reaches the UI even when it falls inside the
// throttle interval (it used to be dropped until something else changed).
func TestRunnerDeliversThrottledUpdate(t *testing.T) {
	var (
		mu   sync.Mutex
		seen int64
	)

	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{}, Post: func(fn func()) { fn() },
		OnUpdate: func(r *Run) {
			mu.Lock()
			seen = r.Snapshot().TotalRows
			mu.Unlock()
		},
	})

	r, _ := rn.newRun("query", "t")
	r.update(func(s *RunSnapshot) { s.State, s.TotalRows = RunFetching, 1 })
	r.update(func(s *RunSnapshot) { s.TotalRows = 2 }) // within updateEvery

	deadline := time.Now().Add(3 * updateEvery)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := seen
		mu.Unlock()

		if got == 2 {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatalf("UI saw TotalRows = %d after %v, want 2", seen, 3*updateEvery)
}
