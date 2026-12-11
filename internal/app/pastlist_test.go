package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// pastScripts are n past script runs with IDs n..1, newest first.
func pastScripts(n int, now time.Time) []store.Run {
	out := make([]store.Run, n)
	for i := range out {
		out[i] = store.Run{ID: int64(n - i), JobID: "j" + string(rune('a'+i)), Started: now.Add(-time.Duration(i+1) * time.Hour), State: "done", Script: true}
	}

	return out
}

// listedScript is a settled listing of one statement.
func listedScript() Script {
	return Script{Statements: []Statement{{Number: 1, State: StatementDone}}}
}

// At most PastListers listings run at once; the rest queue once each and
// start as slots free.
func TestPastListListers(t *testing.T) {
	var l PastList

	l.Set(pastScripts(5, time.Now()), false)

	var started []int64

	for _, id := range []int64{5, 4, 3, 3, 2} {
		if _, ok := l.Start(id); ok {
			started = append(started, id)
		}
	}

	if a, q := l.InFlight(); !slices.Equal(started, []int64{5, 4}) || a != PastListers || q != 2 {
		t.Fatalf("started %v, %d in flight, %d queued; want [5 4], %d, 2 (3 once)", started, a, q, PastListers)
	}

	out := l.Listed(5, nil, listedScript(), nil, 0)
	if !slices.Equal(out.Next, []int64{3}) || len(out.Fold) != 0 {
		t.Errorf("after one listing: %+v, want 3 next", out)
	}

	// Control: a listed run, and a run that is not a script, need none.
	if _, ok := l.Start(5); ok {
		t.Error("a listed run is listed again")
	}

	l.Set(append(pastScripts(5, time.Now()), store.Run{ID: 9, JobID: "q", Started: time.Now()}), false)

	if _, ok := l.Start(9); ok {
		t.Error("a query run is listed")
	}

	// Set drops queued runs gone (run 2 waits; only run 1 stays).
	l.Set(pastScripts(1, time.Now()), false)

	if _, q := l.InFlight(); q != 0 {
		t.Errorf("%d queued after the queued run left", q)
	}
}

// At most MaxPastListings listings are held: the least recently used one
// other than the picked run's is dropped and folded.
func TestPastListEvicts(t *testing.T) {
	var l PastList

	n := MaxPastListings + 1
	l.Set(pastScripts(n, time.Now()), false)

	list := func(id, picked int64) PastListed {
		if _, ok := l.Start(id); !ok {
			t.Fatalf("run %d did not start", id)
		}

		return l.Listed(id, nil, listedScript(), nil, picked)
	}

	for id := int64(1); id < int64(n); id++ {
		if out := list(id, 0); len(out.Fold) != 0 {
			t.Fatalf("under the bound, listing %d folded %v", id, out.Fold)
		}
	}

	// Run 1 is the oldest used but picked: run 2 goes.
	if out := list(int64(n), 1); !slices.Equal(out.Fold, []int64{2}) {
		t.Errorf("over the bound folded %v, want [2]", out.Fold)
	}

	if e, _ := l.Entry(2); e.Script != nil {
		t.Error("the evicted run keeps its statements")
	}

	if e, _ := l.Entry(1); e.Script == nil {
		t.Error("the picked run lost its statements")
	}

	// A listing keeps its statements across Set.
	l.Set(pastScripts(n, time.Now()), false)

	if e, _ := l.Entry(1); e.Script == nil {
		t.Error("Set dropped a listing")
	}
}

// A failed listing folds its node, unless the user unfolded it again
// while it ran: then it lists again.
func TestPastListFailure(t *testing.T) {
	var l PastList

	l.Set(pastScripts(2, time.Now()), false)
	l.Start(2)

	if out := l.Listed(2, nil, Script{}, errors.New("denied"), 0); !slices.Equal(out.Fold, []int64{2}) || out.Again {
		t.Errorf("failed listing: %+v, want fold 2", out)
	}

	if e, _ := l.Entry(2); e.Err != "denied" || e.Listing {
		t.Errorf("entry %+v", e)
	}

	l.Start(1)
	l.Start(1) // unfolded again while listing

	out := l.Listed(1, nil, Script{}, errors.New("late"), 0)
	if len(out.Fold) != 0 || !out.Again {
		t.Errorf("late failure after a new unfold: %+v, want no fold, again", out)
	}

	if _, ok := l.Start(1); !ok {
		t.Error("the run cannot list again")
	}
}

// A listing ended long ago marks statements still listed running as
// unsettled.
func TestPastListUnsettled(t *testing.T) {
	var l PastList

	l.Set(pastScripts(1, time.Now()), false)
	l.Start(1)
	l.Listed(1, nil, Script{Statements: []Statement{{Number: 1, State: StatementRunning}}}, nil, 0)

	if e, _ := l.Entry(1); e.Script == nil || e.Script.Statements[0].State != StatementUnknown {
		t.Errorf("entry %+v", e.Script)
	}
}

func TestPastListNextExpiry(t *testing.T) {
	var l PastList

	now := time.Now()

	if !l.NextExpiry(now).IsZero() {
		t.Error("an empty list expires")
	}

	runs := pastScripts(3, now)
	l.Set(runs, false)

	if got, want := l.NextExpiry(now), runs[2].Started.Add(PastRunWindow); !got.Equal(want) {
		t.Errorf("next expiry %v, want the oldest run's %v", got, want)
	}

	if got := l.NextExpiry(now.Add(PastRunWindow)); !got.IsZero() {
		t.Errorf("past every expiry: %v", got)
	}
}
