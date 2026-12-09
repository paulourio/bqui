package app

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// fakeRun stands for a *Run: an ID and whether it is still going.
type fakeRun struct {
	id      int
	running bool
}

func isRunning(r *fakeRun) bool { return r.running }

func ids(rs []*fakeRun) []int {
	out := make([]int, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.id)
	}

	return out
}

func TestQueryPanesParkTake(t *testing.T) {
	var q QueryPanes[*fakeRun]

	a := &fakeRun{id: 1}
	if closed := q.Park("a", PanesEntry[*fakeRun]{Run: a, Tab: 3}, isRunning); len(closed) != 0 {
		t.Fatalf("closed %v on first park", ids(closed))
	}

	e, ok := q.Take("a")
	if !ok || e.Run != a || e.Tab != 3 {
		t.Fatalf("Take = %+v, %v", e, ok)
	}

	// The run went back to the panes; the tab is still remembered.
	e, ok = q.Take("a")
	if !ok || e.Run != nil || e.Tab != 3 {
		t.Fatalf("second Take = %+v, %v; want the tab only", e, ok)
	}

	if _, ok := q.Take("b"); ok {
		t.Fatal("Take of an unknown key succeeded")
	}
}

func TestQueryPanesReplaceClosesOldRun(t *testing.T) {
	var q QueryPanes[*fakeRun]

	a1, a2 := &fakeRun{id: 1}, &fakeRun{id: 2}
	q.Park("a", PanesEntry[*fakeRun]{Run: a1}, isRunning)

	if closed := q.Park("a", PanesEntry[*fakeRun]{Run: a2}, isRunning); !slices.Equal(ids(closed), []int{1}) {
		t.Fatalf("replacing closed %v, want [1]", ids(closed))
	}

	// Parking the same run again closes nothing.
	if closed := q.Park("a", PanesEntry[*fakeRun]{Run: a2}, isRunning); len(closed) != 0 {
		t.Fatalf("re-parking closed %v", ids(closed))
	}
}

func TestQueryPanesEvictsFinishedRunsAtBound(t *testing.T) {
	var q QueryPanes[*fakeRun]

	// Control: exactly MaxParkedRuns finished runs stay parked.
	for i := range MaxParkedRuns {
		if closed := q.Park(strconv.Itoa(i), PanesEntry[*fakeRun]{Run: &fakeRun{id: i}, Tab: i}, isRunning); len(closed) != 0 {
			t.Fatalf("park %d closed %v under the bound", i, ids(closed))
		}
	}

	// One more evicts the least recently parked finished run.
	closed := q.Park("new", PanesEntry[*fakeRun]{Run: &fakeRun{id: 100}}, isRunning)
	if !slices.Equal(ids(closed), []int{0}) {
		t.Fatalf("closed %v, want [0]", ids(closed))
	}

	if len(q.Runs()) != MaxParkedRuns {
		t.Fatalf("%d parked runs, want %d", len(q.Runs()), MaxParkedRuns)
	}

	// The evicted query still remembers its tab.
	if e, ok := q.Take("0"); !ok || e.Run != nil || e.Tab != 0 {
		t.Fatalf("evicted entry = %+v, %v", e, ok)
	}
}

func TestQueryPanesNeverEvictsRunningRuns(t *testing.T) {
	var q QueryPanes[*fakeRun]

	running := &fakeRun{id: -1, running: true}
	q.Park("running", PanesEntry[*fakeRun]{Run: running}, isRunning)

	for i := range MaxParkedRuns + 3 {
		for _, r := range q.Park(strconv.Itoa(i), PanesEntry[*fakeRun]{Run: &fakeRun{id: i}}, isRunning) {
			if r == running {
				t.Fatal("a running run was evicted")
			}
		}
	}

	if !slices.Contains(q.Runs(), running) {
		t.Fatal("the running run is no longer parked")
	}

	// Once finished, it is the oldest and goes first.
	running.running = false

	closed := q.Park("last", PanesEntry[*fakeRun]{Run: &fakeRun{id: 999}}, isRunning)
	if len(closed) == 0 || closed[0] != running {
		t.Fatalf("closed %v, want the formerly running run first", ids(closed))
	}
}

func TestQueryPanesEntriesBound(t *testing.T) {
	var q QueryPanes[*fakeRun]

	for i := range MaxPanesEntries {
		q.Park(strconv.Itoa(i), PanesEntry[*fakeRun]{Tab: 1}, isRunning)
	}

	if _, ok := q.Take("0"); !ok {
		t.Fatal("control: the oldest entry is gone at the bound")
	}

	q.Park("over", PanesEntry[*fakeRun]{Tab: 1}, isRunning)

	if _, ok := q.Take("0"); ok {
		t.Fatal("the oldest entry survived past the bound")
	}

	if len(q.order) != MaxPanesEntries || len(q.entries) != MaxPanesEntries {
		t.Fatalf("order %d, entries %d; want %d", len(q.order), len(q.entries), MaxPanesEntries)
	}
}

func TestQueryPanesClear(t *testing.T) {
	var q QueryPanes[*fakeRun]

	q.Park("a", PanesEntry[*fakeRun]{Run: &fakeRun{id: 1}}, isRunning)
	q.Park("b", PanesEntry[*fakeRun]{Tab: 2}, isRunning)
	q.Park("c", PanesEntry[*fakeRun]{Run: &fakeRun{id: 3, running: true}}, isRunning)

	if closed := q.Clear(); !slices.Equal(ids(closed), []int{1, 3}) {
		t.Fatalf("Clear returned %v, want [1 3]", ids(closed))
	}

	if len(q.Runs()) != 0 {
		t.Fatal("runs left after Clear")
	}
}

func TestQueryPanesForget(t *testing.T) {
	var q QueryPanes[*fakeRun]

	// Zero value: unknown key returns zero, false.
	if r, ok := q.Forget("missing"); ok || r != nil {
		t.Fatalf("Forget on empty = (%v, %v), want (nil, false)", r, ok)
	}

	running := &fakeRun{id: 1, running: true}
	finished := &fakeRun{id: 2}
	q.Park("run", PanesEntry[*fakeRun]{Run: running, Tab: 1}, isRunning)
	q.Park("done", PanesEntry[*fakeRun]{Run: finished, Tab: 2}, isRunning)
	q.Park("tabonly", PanesEntry[*fakeRun]{Tab: 3}, isRunning)

	// Forget drops a running parked run and returns it for cancellation.
	r, ok := q.Forget("run")
	if !ok || r != running {
		t.Fatalf("Forget(run) = (%v, %v), want (%v, true)", r, ok, running)
	}

	if _, found := q.Take("run"); found {
		t.Fatal("forgotten key still present in Take")
	}

	// Forget on a tab-only entry removes it and returns false (no run to cancel).
	if r, ok := q.Forget("tabonly"); ok || r != nil {
		t.Fatalf("Forget(tabonly) = (%v, %v), want (nil, false)", r, ok)
	}

	if _, found := q.Take("tabonly"); found {
		t.Fatal("forgotten tab-only key still present in Take")
	}

	// Untouched entry remains intact.
	if !slices.Equal(ids(q.Runs()), []int{2}) {
		t.Fatalf("remaining runs = %v, want [2]", ids(q.Runs()))
	}
}

func TestPastRunNote(t *testing.T) {
	at := time.Date(2026, 12, 1, 14, 5, 0, 0, time.Local)

	for _, tc := range []struct {
		run  store.Run
		want string
		ok   bool
	}{
		{store.Run{JobID: "j", Started: at, State: "done", Rows: 1204}, "Last run 2026-12-01 14:05 · 1,204 rows", true},
		{store.Run{JobID: "j", Started: at, State: "done", Rows: 1}, "Last run 2026-12-01 14:05 · 1 row", true},
		{store.Run{JobID: "j", Started: at, State: "failed"}, "Last run 2026-12-01 14:05 · failed", true},
		{store.Run{JobID: "j", Started: at, State: "cancelled"}, "Last run 2026-12-01 14:05 · cancelled", true},
		{store.Run{Started: at, State: "done"}, "", false}, // no job: nothing to show
	} {
		got, ok := PastRunNote(tc.run)
		if got != tc.want || ok != tc.ok {
			t.Errorf("PastRunNote(%+v) = %q, %v; want %q, %v", tc.run, got, ok, tc.want, tc.ok)
		}
	}
}

// TestOpensPastRun: only the current account's latest run that finished
// successfully less than PastRunFresh ago opens by itself, with controls
// on each side of the 12 h bound.
func TestOpensPastRun(t *testing.T) {
	const you = "you@example.com"

	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	ended := func(ago time.Duration) store.Run {
		// Started 5 minutes before it ended: the window counts from the end.
		return store.Run{
			JobID: "j", User: you, State: "done", Rows: 10,
			Started: now.Add(-ago - 5*time.Minute), Elapsed: 5 * time.Minute,
		}
	}
	with := func(r store.Run, edit func(*store.Run)) store.Run { edit(&r); return r }

	for _, tc := range []struct {
		name string
		run  store.Run
		user string
		want bool
	}{
		{"fresh", ended(time.Hour), you, true},
		{"11h59m", ended(11*time.Hour + 59*time.Minute), you, true},
		{"12h01m", ended(12*time.Hour + time.Minute), you, false},
		{"exactly 12h", ended(PastRunFresh), you, false},
		{"ended now", ended(0), you, true},
		{"ended in the future", ended(-time.Minute), you, false},
		// Started 12 h 3 m ago but ended 11 h 58 m ago: the end counts.
		{"long run", with(ended(11*time.Hour+58*time.Minute), func(r *store.Run) { r.Started = r.Started.Add(-time.Minute) }), you, true},
		{"another account", ended(time.Hour), "ana@example.com", false},
		{"no current account", ended(time.Hour), "", false},
		{"run names no account", with(ended(time.Hour), func(r *store.Run) { r.User = "" }), "", false},
		{"failed", with(ended(time.Hour), func(r *store.Run) { r.State = "failed" }), you, false},
		{"cancelled", with(ended(time.Hour), func(r *store.Run) { r.State = "cancelled" }), you, false},
		{"no job", with(ended(time.Hour), func(r *store.Run) { r.JobID = "" }), you, false},
		{"no start", with(ended(time.Hour), func(r *store.Run) { r.Started = time.Time{} }), you, false},
		{"no state", with(ended(time.Hour), func(r *store.Run) { r.State = "" }), you, false},
	} {
		if got := OpensPastRun(tc.run, tc.user, now); got != tc.want {
			t.Errorf("%s: OpensPastRun = %v, want %v", tc.name, got, tc.want)
		}
	}
}
