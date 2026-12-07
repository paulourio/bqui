package app

import (
	"maps"
	"path/filepath"
	"strings"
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
// while an editor run of it goes (in any window), then how its last run
// ended until the user opens the query (Seen). Each run is a token
// Started hands out, so its end lands on the query's current path after
// a rename or move. Safe for concurrent use.
type QueryStatus struct {
	mu   sync.Mutex
	byID map[string]queryEntry
	runs map[int]string // run token → its query's path
	next int
	now  func() time.Time
}

type queryEntry struct {
	state   QueryState
	at      time.Time // started while running, finished after
	running int       // runs of the query still going
}

// NewQueryStatus makes an empty status table.
func NewQueryStatus() *QueryStatus {
	return &QueryStatus{byID: map[string]queryEntry{}, runs: map[int]string{}, now: time.Now}
}

// Started notes a run of the query at path and returns its token for
// Finished.
func (q *QueryStatus) Started(path string) int {
	q.mu.Lock()
	defer q.mu.Unlock()

	e := q.byID[path]
	if e.running == 0 {
		e.at = q.now()
	}

	e.state = QueryRunning
	e.running++
	q.byID[path] = e
	q.next++
	q.runs[q.next] = path

	return q.next
}

// Finished notes how run token ended and returns its query's path (false
// for an unknown token). The query stays running while another run of
// it goes.
func (q *QueryStatus) Finished(token int, st RunState) (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	path, ok := q.runs[token]
	if !ok {
		return "", false
	}

	delete(q.runs, token)

	e := q.byID[path]
	if e.running--; e.running > 0 {
		q.byID[path] = e

		return path, true
	}

	e.running, e.state, e.at = 0, QueryDone, q.now()

	switch st {
	case RunFailed:
		e.state = QueryFailed
	case RunCancelled:
		e.state = QueryCancelled
	case RunDone, RunRunning, RunFetching:
	}

	q.byID[path] = e
	q.evict()

	return path, true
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

// Moved follows a query renamed or moved from one path to another, its
// runs included.
func (q *QueryStatus) Moved(from, to string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.move(func(p string) (string, bool) { return to, p == from })
}

// MovedDir follows the queries of a workbook folder renamed from one path
// to another.
func (q *QueryStatus) MovedDir(from, to string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	prefix := filepath.Clean(from) + string(filepath.Separator)

	q.move(func(p string) (string, bool) {
		rest, ok := strings.CutPrefix(p, prefix)

		return filepath.Join(to, rest), ok
	})
}

// move rewrites every path rename maps (entries and runs).
func (q *QueryStatus) move(rename func(string) (string, bool)) {
	// Collect, then apply: a moved entry is never ranged over again, even
	// when its new path would be renamed too.
	moved := map[string]queryEntry{}

	for p, e := range q.byID {
		if np, ok := rename(p); ok {
			delete(q.byID, p)
			moved[np] = e
		}
	}

	maps.Copy(q.byID, moved)

	for t, p := range q.runs {
		if np, ok := rename(p); ok {
			q.runs[t] = np
		}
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
