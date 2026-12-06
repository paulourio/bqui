package app

import (
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestQueryStatus(t *testing.T) {
	q := NewQueryStatus()

	q.Started("a.sql")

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
		q.Finished("a.sql", tc.run)

		if st, _ := q.State("a.sql"); st != tc.want {
			t.Errorf("finished %v: %v, want %v", tc.run, st, tc.want)
		}
	}

	q.Seen("a.sql")

	if st, _ := q.State("a.sql"); st != QueryIdle {
		t.Errorf("seen: %v", st)
	}

	q.Started("b.sql")
	q.Moved("b.sql", "c.sql")

	if st, _ := q.State("c.sql"); st != QueryRunning {
		t.Errorf("moved: %v", st)
	}

	if st, _ := q.State("b.sql"); st != QueryIdle {
		t.Errorf("old path after a move: %v", st)
	}

	q.Keep(func(p string) bool { return p != "c.sql" })

	if q.Len() != 1 {
		t.Errorf("Keep dropped a running query: %d left", q.Len())
	}

	q.Finished("c.sql", RunDone)
	q.Keep(func(p string) bool { return p != "c.sql" })

	if q.Len() != 0 {
		t.Errorf("Keep left %d", q.Len())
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
			q.Finished(strconv.Itoa(i)+".sql", RunDone)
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
				q.Started(p)
				q.Finished(p, RunDone)
				q.State(p)
				q.Seen(p)
			}
		})
	}

	wg.Wait()
}
