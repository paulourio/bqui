package app

import (
	"sync"
	"time"
)

// QueryState is a Workbooks query row's run status.
type QueryState uint8

// The query states: idle shows the row's own icon.
const (
	QueryIdle QueryState = iota
	QueryRunning
	QueryDone
	QueryFailed
	QueryCancelled
)

// MaxQueryStatuses bounds the finished statuses kept: past it the oldest
// finished ones are dropped (their rows show their own icon again).
// Running ones are never dropped; MaxRunningQueries per window bounds
// them.
const MaxQueryStatuses = 512

// QueryStatus is the run status of each library query, by path: running
// while an editor run of it goes, then how it ended until the user opens
// the query (Seen). Safe for concurrent use.
type QueryStatus struct {
	mu   sync.Mutex
	byID map[string]queryEntry
	now  func() time.Time
}

type queryEntry struct {
	state QueryState
	at    time.Time // started while running, finished after
}

// NewQueryStatus makes an empty status table.
func NewQueryStatus() *QueryStatus {
	return &QueryStatus{byID: map[string]queryEntry{}, now: time.Now}
}

// Started notes a run of the query at path.
func (q *QueryStatus) Started(path string) {
	if path == "" {
		return
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	q.byID[path] = queryEntry{state: QueryRunning, at: q.now()}
}

// Finished notes how the query's run ended.
func (q *QueryStatus) Finished(path string, st RunState) {
	if path == "" {
		return
	}

	state := QueryDone

	switch st {
	case RunFailed:
		state = QueryFailed
	case RunCancelled:
		state = QueryCancelled
	case RunDone, RunRunning, RunFetching:
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	q.byID[path] = queryEntry{state: state, at: q.now()}
	q.evict()
}

// evict drops the oldest finished entries past MaxQueryStatuses.
func (q *QueryStatus) evict() {
	finished := 0

	for _, e := range q.byID {
		if e.state != QueryRunning {
			finished++
		}
	}

	for ; finished > MaxQueryStatuses; finished-- {
		oldest, at := "", time.Time{}

		for p, e := range q.byID {
			if e.state != QueryRunning && (oldest == "" || e.at.Before(at)) {
				oldest, at = p, e.at
			}
		}

		delete(q.byID, oldest)
	}
}

// Seen notes that the user opened the query: a finished status goes back
// to idle; a running one stays.
func (q *QueryStatus) Seen(path string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if e, ok := q.byID[path]; ok && e.state != QueryRunning {
		delete(q.byID, path)
	}
}

// State is the query's status and when it started (running) or finished.
func (q *QueryStatus) State(path string) (QueryState, time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()

	e := q.byID[path]

	return e.state, e.at
}

// Moved follows a query renamed or moved from one path to another.
func (q *QueryStatus) Moved(from, to string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if e, ok := q.byID[from]; ok {
		delete(q.byID, from)
		q.byID[to] = e
	}
}

// Keep drops the finished statuses of paths keep rejects (queries no
// longer in the library); a running one stays until its run ends.
func (q *QueryStatus) Keep(keep func(path string) bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	for p, e := range q.byID {
		if e.state != QueryRunning && !keep(p) {
			delete(q.byID, p)
		}
	}
}

// Len is how many statuses are kept (tests).
func (q *QueryStatus) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()

	return len(q.byID)
}

// QueryStatusTip words a status for the row's tooltip: "Running since
// 08:41", "Finished 08:42 · Failed"; "" when idle.
func QueryStatusTip(st QueryState, at time.Time) string {
	hm := at.Local().Format("15:04")

	switch st {
	case QueryRunning:
		return "Running since " + hm
	case QueryDone:
		return "Finished " + hm + " · Succeeded"
	case QueryFailed:
		return "Finished " + hm + " · Failed"
	case QueryCancelled:
		return "Finished " + hm + " · Cancelled"
	case QueryIdle:
	}

	return ""
}
