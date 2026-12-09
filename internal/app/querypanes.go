package app

import (
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// Bounds of QueryPanes.
const (
	// MaxParkedRuns is how many finished runs stay parked: each one holds
	// its first page in memory and its spill file on disk (both inside the
	// results cache budget). Parking another closes the least recently
	// shown one. Running runs are never closed by eviction.
	MaxParkedRuns = 8
	// MaxRunningQueries caps the runs going on at once in a window, the
	// shown one included: Run is refused at this count, so the running
	// runs that eviction may not close stay bounded too.
	MaxRunningQueries = 8
	// MaxPanesEntries bounds the remembered bottom tabs (a few bytes each).
	MaxPanesEntries = 256
)

// PanesEntry is what a query's bottom panes showed when another query was
// opened: the run (the zero R: none), with whatever the UI needs to show
// it again, and the selected bottom tab.
type PanesEntry[R comparable] struct {
	Run R
	Tab int
}

// QueryPanes remembers, for each document key, the panes' run and tab, so
// opening the query again shows them without another request; a running
// run keeps running meanwhile. The zero value is ready to use. It is not
// safe for concurrent use (the window's main thread owns it).
type QueryPanes[R comparable] struct {
	order   []string // least recently parked first
	entries map[string]PanesEntry[R]
}

// Park stores e under key, replacing what was there. It returns the runs
// to close: a replaced run that is not e's, and the least recently parked
// finished runs beyond MaxParkedRuns. running reports whether a run is
// still going (those are never returned).
func (q *QueryPanes[R]) Park(key string, e PanesEntry[R], running func(R) bool) []R {
	var zero R

	var out []R

	if old, ok := q.entries[key]; ok && old.Run != zero && old.Run != e.Run {
		out = append(out, old.Run)
	}

	q.remove(key)

	if q.entries == nil {
		q.entries = map[string]PanesEntry[R]{}
	}

	q.entries[key] = e
	q.order = append(q.order, key)

	return append(out, q.evict(running)...)
}

// Take returns key's entry and forgets its run: the caller shows it and
// owns it again. The tab stays remembered.
func (q *QueryPanes[R]) Take(key string) (PanesEntry[R], bool) {
	e, ok := q.entries[key]
	if !ok {
		return e, false
	}

	var zero R

	if e.Run != zero {
		q.entries[key] = PanesEntry[R]{Tab: e.Tab}
	}

	return e, true
}

// Runs returns the parked runs, least recently parked first.
func (q *QueryPanes[R]) Runs() []R {
	var zero R

	var out []R

	for _, k := range q.order {
		if r := q.entries[k].Run; r != zero {
			out = append(out, r)
		}
	}

	return out
}

// Clear forgets every entry and returns the parked runs to close.
func (q *QueryPanes[R]) Clear() []R {
	out := q.Runs()
	q.order, q.entries = nil, nil

	return out
}

// Forget removes key's tracked entry (its remembered tab and any parked
// run) and returns the parked run to cancel and close, if one was present.
func (q *QueryPanes[R]) Forget(key string) (R, bool) {
	var zero R

	e, ok := q.entries[key]
	if !ok {
		return zero, false
	}

	q.remove(key)

	if e.Run == zero {
		return zero, false
	}

	return e.Run, true
}

func (q *QueryPanes[R]) remove(key string) {
	if _, ok := q.entries[key]; !ok {
		return
	}

	delete(q.entries, key)

	for i, k := range q.order {
		if k == key {
			q.order = append(q.order[:i], q.order[i+1:]...)

			break
		}
	}
}

// evict closes finished runs beyond MaxParkedRuns and drops entries beyond
// MaxPanesEntries, oldest first, skipping running runs.
func (q *QueryPanes[R]) evict(running func(R) bool) []R {
	var zero R

	var out []R

	finished := 0

	for _, k := range q.order {
		if r := q.entries[k].Run; r != zero && !running(r) {
			finished++
		}
	}

	for i := 0; i < len(q.order) && finished > MaxParkedRuns; i++ {
		k := q.order[i]
		e := q.entries[k]

		if e.Run == zero || running(e.Run) {
			continue
		}

		out = append(out, e.Run)
		q.entries[k] = PanesEntry[R]{Tab: e.Tab}
		finished--
	}

	for i := 0; i < len(q.order) && len(q.order) > MaxPanesEntries; {
		k := q.order[i]
		if r := q.entries[k].Run; r != zero {
			i++ // a run is closed only by the rule above

			continue
		}

		delete(q.entries, k)
		q.order = append(q.order[:i], q.order[i+1:]...)
	}

	return out
}

// PastRunNote describes a query's latest recorded run for the empty
// results pane, which offers to show its results; ok is false when the
// run has no job to show them from.
func PastRunNote(r store.Run) (string, bool) {
	if r.JobID == "" {
		return "", false
	}

	note := "Last run " + r.Started.Local().Format("2006-01-02 15:04")

	switch r.State {
	case "failed":
		note += " · failed"
	case "cancelled":
		note += " · cancelled"
	default:
		unit := " rows"
		if r.Rows == 1 {
			unit = " row"
		}

		note += " · " + CountInt(r.Rows) + unit
	}

	return note, true
}

// PastRunFresh is how long after a run ended opening its query shows the
// run's results by itself. BigQuery keeps a query's anonymous result table
// for about 24 hours; half of that keeps the read well before it expires.
const PastRunFresh = 12 * time.Hour

// OpensPastRun reports whether opening a query loads r, its latest run
// (LatestQueryRun), with no click: r has a job, ran as user (the account
// bqui last ran BigQuery as, Workspace.RunUser), finished successfully,
// and ended less than PastRunFresh before now. A run missing any of these
// fields, or ending after now (the clock moved back), is offered with the
// link only (PastRunNote).
func OpensPastRun(r store.Run, user string, now time.Time) bool {
	if r.JobID == "" || r.User == "" || r.User != user || r.State != "done" || r.Started.IsZero() {
		return false
	}

	age := now.Sub(r.Started.Add(r.Elapsed))

	return age >= 0 && age < PastRunFresh
}

// RunningCount counts the runs reported running among rs.
func RunningCount[R any](rs []R, running func(R) bool) int {
	n := 0

	for _, r := range rs {
		if running(r) {
			n++
		}
	}

	return n
}
