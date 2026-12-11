package app

import (
	"slices"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// PastEntry is a past run in the job tree, with its statements once
// listed.
type PastEntry struct {
	Run    store.Run
	Script *Script       // its statements (nil: not listed)
	Parent *bigquery.Job // its job, read with the listing
	Err    string        // why the statements could not be listed ("" none)
	// Listing is set while a listing is in flight; again when the user
	// unfolded the node once more meanwhile.
	Listing, again bool
	used           uint64 // last unfold or pick (least recently used goes first)
}

// Ref is the past run's job.
func (e PastEntry) Ref() bq.JobRef {
	return bq.JobRef{Project: e.Run.Project, Location: e.Run.Location, JobID: e.Run.JobID}
}

// PastList is the job tree's past runs (PastRuns) and the bounded,
// lazy listing of their statements: at most PastListers listings run at
// once, the rest wait in a queue (no duplicates, at most one per run),
// and at most MaxPastListings listings are held; the least recently used
// one goes first. Not safe for concurrent use: the tree's main thread
// owns it, and listings run elsewhere between Start and Listed.
type PastList struct {
	entries []PastEntry // newest first, at most MaxPastRuns
	cut     bool
	queue   []int64
	active  int
	clock   uint64
}

// Set replaces the runs (newest first, as PastRuns keeps them); a run
// still listed keeps its statements, listing and use. Queued listings of
// runs gone are dropped.
func (l *PastList) Set(runs []store.Run, cut bool) {
	entries := make([]PastEntry, 0, len(runs))

	for _, r := range runs {
		e := PastEntry{Run: r}
		if old := l.entry(r.ID); old != nil {
			e = *old
			e.Run = r
		}

		entries = append(entries, e)
	}

	l.entries, l.cut = entries, cut
	l.queue = slices.DeleteFunc(l.queue, func(id int64) bool { return l.entry(id) == nil })
}

func (l *PastList) entry(id int64) *PastEntry {
	if id == 0 {
		return nil
	}

	for i := range l.entries {
		if l.entries[i].Run.ID == id {
			return &l.entries[i]
		}
	}

	return nil
}

// Entry is past run id's entry (ok false: not listed).
func (l *PastList) Entry(id int64) (PastEntry, bool) {
	if e := l.entry(id); e != nil {
		return *e, true
	}

	return PastEntry{}, false
}

// Has reports whether past run id is listed.
func (l *PastList) Has(id int64) bool { return l.entry(id) != nil }

// Nodes are the runs as JobTree takes them, and whether runs of the
// window were left out.
func (l *PastList) Nodes() ([]PastNode, bool) {
	out := make([]PastNode, 0, len(l.entries))
	for _, e := range l.entries {
		out = append(out, PastNode{Run: e.Run, Script: e.Script, Error: e.Err})
	}

	return out, l.cut
}

// Touch marks past run id used now (unfolded or picked).
func (l *PastList) Touch(id int64) {
	if e := l.entry(id); e != nil {
		l.clock++
		e.used = l.clock
	}
}

// Start asks to list past script id's statements: ok is true when the
// caller lists them now (with ref) and reports with Listed. A run that is
// not a script, or is listed, needs none; one being listed is listed
// again if that listing fails (the user asked again); past PastListers
// listings in flight it waits in the queue.
func (l *PastList) Start(id int64) (ref bq.JobRef, ok bool) {
	e := l.entry(id)

	switch {
	case e == nil || !e.Run.Script || e.Script != nil:
		return bq.JobRef{}, false
	case e.Listing:
		e.again = true

		return bq.JobRef{}, false
	case l.active >= PastListers:
		if !slices.Contains(l.queue, id) {
			l.queue = append(l.queue, id)
		}

		return bq.JobRef{}, false
	}

	e.Listing, e.again = true, false
	l.active++

	return e.Ref(), true
}

// PastListed is what Listed asks of the tree: the runs whose listings to
// start now (Start each), the nodes to fold (their statements dropped, or
// a listing failed), and whether a failed listing goes again because the
// user unfolded the node meanwhile.
type PastListed struct {
	Next  []int64
	Fold  []int64
	Again bool
}

// Listed takes past script id's listing (err: it failed). A run that
// succeeded marks its handled failures (succeeded: the run ended done)
// and, since the run ended long ago, any statement still listed running
// as unsettled. Beyond MaxPastListings the least recently used listing
// other than picked's is dropped. Queued runs fill the freed slots.
func (l *PastList) Listed(id int64, parent *bigquery.Job, sc Script, err error, picked int64) PastListed {
	var out PastListed

	l.active--

	if e := l.entry(id); e != nil {
		e.Listing = false

		switch {
		case err != nil && e.again:
			e.again, out.Again = false, true
		case err != nil:
			e.Err = err.Error()
			out.Fold = append(out.Fold, id)
		default:
			if sc = MarkHandled(sc, e.Run.State == "done"); !sc.Settled() {
				sc = sc.MarkUnsettled()
			}

			e.Script, e.Parent, e.Err, e.again = &sc, parent, "", false
			l.Touch(id)
			out.Fold = append(out.Fold, l.evict(picked)...)
		}
	}

	for len(l.queue) > 0 && l.active+len(out.Next) < PastListers {
		out.Next = append(out.Next, l.queue[0])
		l.queue = l.queue[1:]
	}

	return out
}

// evict drops the least recently used listings beyond MaxPastListings,
// except picked's, and returns their runs.
func (l *PastList) evict(picked int64) []int64 {
	var out []int64

	for {
		listed, lru := 0, -1

		for i, e := range l.entries {
			if e.Script == nil {
				continue
			}

			listed++

			if e.Run.ID != picked && (lru < 0 || e.used < l.entries[lru].used) {
				lru = i
			}
		}

		if listed <= MaxPastListings || lru < 0 {
			return out
		}

		e := &l.entries[lru]
		e.Script, e.Parent = nil, nil
		out = append(out, e.Run.ID)
	}
}

// InFlight is the listings running and waiting (tests).
func (l *PastList) InFlight() (active, queued int) { return l.active, len(l.queue) }

// NextExpiry is when the oldest listed run leaves PastRunWindow after now
// (zero: none listed, or none ever will).
func (l *PastList) NextExpiry(now time.Time) time.Time {
	var next time.Time

	for _, e := range l.entries {
		at := e.Run.Started.Add(PastRunWindow)
		if at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}

	return next
}
