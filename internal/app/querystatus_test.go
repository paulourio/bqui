package app

import (
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestQueryStatus(t *testing.T) {
	q := NewQueryStatus()

	run := q.Started("a.sql")

	if st, _ := q.State("a.sql"); st != QueryRunning {
		t.Errorf("started: %v", st)
	}

	q.Seen("a.sql") // opened while running: stays running

	if st, _ := q.State("a.sql"); st != QueryRunning {
		t.Errorf("seen while running: %v", st)
	}

	for _, tc := range []struct {
		run  RunState
		want QueryState
	}{{RunDone, QueryDone}, {RunFailed, QueryFailed}, {RunCancelled, QueryCancelled}} {
		if p, ok := q.Finished(run, tc.run); !ok || p != "a.sql" {
			t.Errorf("finished %v: %q %v", tc.run, p, ok)
		}

		if st, _ := q.State("a.sql"); st != tc.want {
			t.Errorf("finished %v: %v, want %v", tc.run, st, tc.want)
		}

		run = q.Started("a.sql")
	}

	q.Finished(run, RunDone)

	if _, ok := q.Finished(run, RunDone); ok {
		t.Error("a token finished twice")
	}

	q.Seen("a.sql")

	if st, _ := q.State("a.sql"); st != QueryIdle {
		t.Errorf("seen: %v", st)
	}

	q.Keep(func(string) bool { return false })

	if q.Len() != 0 {
		t.Errorf("Keep left %d", q.Len())
	}
}

// A run's end lands on its query's path after a rename or a move, also
// of the whole workbook.
func TestQueryStatusMoves(t *testing.T) {
	q := NewQueryStatus()

	run := q.Started("b.sql")
	q.Moved("b.sql", "c.sql")

	if st, _ := q.State("c.sql"); st != QueryRunning {
		t.Errorf("moved: %v", st)
	}

	if p, _ := q.Finished(run, RunDone); p != "c.sql" {
		t.Errorf("finished at %q, want the new path", p)
	}

	if st, _ := q.State("b.sql"); st != QueryIdle {
		t.Errorf("old path: %v", st)
	}

	wb, other := filepath.Join("lib", "wb"), filepath.Join("lib", "wb2")
	run = q.Started(filepath.Join(wb, "q.sql"))
	keep := q.Started(filepath.Join(other, "q.sql"))
	q.MovedDir(wb, filepath.Join("lib", "renamed"))

	if p, _ := q.Finished(run, RunFailed); p != filepath.Join("lib", "renamed", "q.sql") {
		t.Errorf("workbook rename: finished at %q", p)
	}

	if p, _ := q.Finished(keep, RunDone); p != filepath.Join(other, "q.sql") {
		t.Errorf("a workbook whose name starts alike moved: %q", p)
	}

	// A folder moved under itself: each status moves once, never again
	// as the move goes on (it ranged over the map it inserted into).
	for i := range 50 {
		q.Started(filepath.Join("lib", "nest", "q"+strconv.Itoa(i)+".sql"))
	}

	q.MovedDir(filepath.Join("lib", "nest"), filepath.Join("lib", "nest", "inner"))

	for i := range 50 {
		name := "q" + strconv.Itoa(i) + ".sql"
		if st, _ := q.State(filepath.Join("lib", "nest", "inner", name)); st != QueryRunning {
			t.Fatalf("%s after a move under itself: %v", name, st)
		}
	}
}

// The same query running twice stays running until both runs end.
func TestQueryStatusTwoRuns(t *testing.T) {
	q := NewQueryStatus()
	a, b := q.Started("a.sql"), q.Started("a.sql")

	q.Finished(a, RunDone)

	if st, _ := q.State("a.sql"); st != QueryRunning {
		t.Errorf("one of two runs ended: %v", st)
	}

	q.Finished(b, RunFailed)

	if st, _ := q.State("a.sql"); st != QueryFailed {
		t.Errorf("both ended: %v", st)
	}
}

// Past MaxQueryStatuses finished entries the oldest go; running ones
// never do.
func TestQueryStatusBound(t *testing.T) {
	for _, n := range []int{MaxQueryStatuses, MaxQueryStatuses + 1} {
		q := NewQueryStatus()
		clock := time.Unix(0, 0)
		q.now = func() time.Time { clock = clock.Add(time.Second); return clock }

		q.Started("running.sql")

		for i := range n {
			q.Finished(q.Started(strconv.Itoa(i)+".sql"), RunDone)
		}

		if got, want := q.Len(), min(n, MaxQueryStatuses)+1; got != want {
			t.Errorf("%d finished: %d kept, want %d", n, got, want)
		}

		if st, _ := q.State("0.sql"); (st == QueryIdle) != (n > MaxQueryStatuses) {
			t.Errorf("%d finished: the oldest is %v", n, st)
		}

		if st, _ := q.State("running.sql"); st != QueryRunning {
			t.Errorf("%d finished: the running query was dropped", n)
		}
	}

	// Concurrent use (run with -race).
	q := NewQueryStatus()

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 200 {
				p := strconv.Itoa(g*1000+i) + ".sql"
				q.Finished(q.Started(p), RunDone)
				q.State(p)
				q.Seen(p)
				q.Moved(p, p+"x")
			}
		})
	}

	wg.Wait()
}
