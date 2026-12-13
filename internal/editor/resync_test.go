package editor

import (
	"slices"
	"testing"
	"time"
)

// t0 is the tests' clock start.
var t0 = time.Unix(1_000_000, 0)

// TestResyncGateRetries: an unanswered request is asked again after
// ResyncRetryAfter (from the timer, Overdue) or after resyncRetryFails
// more failed deltas, at most MaxResyncAsks times; an answer resets it.
func TestResyncGateRetries(t *testing.T) {
	var g ResyncGate

	if !g.Request("q1", t0) {
		t.Fatal("the first Request did not ask")
	}

	// Under the delay: neither the timer nor a few failed deltas ask.
	if doc, ok := g.Overdue(t0.Add(ResyncRetryAfter - time.Millisecond)); ok {
		t.Fatalf("Overdue before the delay asked again for %q", doc)
	}

	for i := 1; i < resyncRetryFails; i++ {
		if g.Request("q1", t0.Add(time.Millisecond)) {
			t.Fatalf("failed delta %d under the bound asked again", i)
		}
	}

	// The resyncRetryFails-th failed delta asks again (ask 2).
	if !g.Request("q1", t0.Add(time.Millisecond)) {
		t.Fatal("failed deltas past the bound did not ask again")
	}

	// The timer asks again once the delay passed since that ask (ask 3).
	at := t0.Add(time.Millisecond + ResyncRetryAfter)
	if doc, ok := g.Overdue(at); !ok || doc != "q1" {
		t.Fatalf("Overdue after the delay = %q, %v; want q1, true", doc, ok)
	}

	// MaxResyncAsks reached: no more asks, by timer or by deltas.
	later := at.Add(10 * ResyncRetryAfter)
	if _, ok := g.Overdue(later); ok {
		t.Fatalf("asked more than %d times", MaxResyncAsks)
	}

	if g.Request("q1", later) {
		t.Fatalf("a failed delta asked more than %d times", MaxResyncAsks)
	}

	if !g.Pending() {
		t.Fatal("the gate gave up the request")
	}

	// An answer resets the count: the next mismatch asks at once.
	g.Answered("q1")

	if !g.Request("q1", later) {
		t.Fatal("a new mismatch after the answer did not ask")
	}
}

// recorder makes callbacks that record their names when run.
type recorder struct{ ran []string }

func (r *recorder) cb(name string) func() { return func() { r.ran = append(r.ran, name) } }

func run(fns []func()) {
	for _, f := range fns {
		f()
	}
}

func TestResyncGateHoldsUntilAnswered(t *testing.T) {
	var (
		g   ResyncGate
		rec recorder
	)

	if g.Hold(rec.cb("before")) {
		t.Fatal("Hold with no request in flight held the callback")
	}

	if !g.Request("q1", t0) {
		t.Fatal("the first Request did not ask the page")
	}

	if g.Request("q1", t0) {
		t.Error("a second Request for the same document asked again")
	}

	if !g.Hold(rec.cb("save")) || !g.Hold(rec.cb("quit")) {
		t.Fatal("Hold with a request in flight did not hold")
	}

	// An answer about another document changes nothing.
	if fns := g.Answered("q2"); fns != nil || !g.Pending() {
		t.Fatalf("an answer for q2 released %d callbacks, pending %v", len(fns), g.Pending())
	}

	run(g.Answered("q1"))

	if !slices.Equal(rec.ran, []string{"save", "quit"}) || g.Pending() {
		t.Fatalf("after the answer: ran %q, pending %v", rec.ran, g.Pending())
	}

	if g.Hold(rec.cb("after")) {
		t.Error("Hold after the answer held the callback")
	}
}

// TestResyncGateEmptyDoc: a document with no key still asks once and
// holds flushes, which an empty key standing for "none" did not.
func TestResyncGateEmptyDoc(t *testing.T) {
	var (
		g   ResyncGate
		rec recorder
	)

	if !g.Request("", t0) {
		t.Fatal("Request for an empty document key did not ask the page")
	}

	if g.Request("", t0) {
		t.Error("a second Request for the empty key asked again")
	}

	if !g.Hold(rec.cb("save")) {
		t.Fatal("Hold during a request for the empty key did not hold")
	}

	run(g.Answered(""))

	if !slices.Equal(rec.ran, []string{"save"}) || g.Pending() {
		t.Fatalf("after the answer: ran %q, pending %v", rec.ran, g.Pending())
	}
}

func TestResyncGateReleasedByFullReport(t *testing.T) {
	var (
		g   ResyncGate
		rec recorder
	)

	g.Request("q1", t0)
	g.Hold(rec.cb("save"))
	run(g.Release())

	if !slices.Equal(rec.ran, []string{"save"}) || g.Pending() {
		t.Fatalf("after Release: ran %q, pending %v", rec.ran, g.Pending())
	}

	// The page's late answer then changes nothing.
	if fns := g.Answered("q1"); fns != nil {
		t.Errorf("a late answer released %d callbacks", len(fns))
	}
}

// TestResyncGateOtherDoc: a document that falls out of step while
// another's request is in flight asks for itself; the first document's
// answer no longer ends the request.
func TestResyncGateOtherDoc(t *testing.T) {
	var g ResyncGate

	g.Request("q1", t0)

	if !g.Request("q2", t0) {
		t.Fatal("Request for another document did not ask the page")
	}

	g.Hold(func() {})

	if fns := g.Answered("q1"); fns != nil || !g.Pending() {
		t.Fatalf("q1's answer released %d callbacks, pending %v", len(fns), g.Pending())
	}

	if fns := g.Answered("q2"); len(fns) != 1 || g.Pending() {
		t.Fatalf("q2's answer released %d callbacks, pending %v", len(fns), g.Pending())
	}
}

// TestResyncGateBound holds MaxHeldFlushes callbacks (the control) and
// refuses one more, which the caller runs at once.
func TestResyncGateBound(t *testing.T) {
	var g ResyncGate

	g.Request("q1", t0)

	for i := range MaxHeldFlushes {
		if !g.Hold(func() {}) {
			t.Fatalf("Hold %d of %d refused", i+1, MaxHeldFlushes)
		}
	}

	if g.Hold(func() {}) {
		t.Fatalf("Hold past %d held", MaxHeldFlushes)
	}

	if fns := g.Release(); len(fns) != MaxHeldFlushes {
		t.Fatalf("Release returned %d callbacks, want %d", len(fns), MaxHeldFlushes)
	}
}

// A request the page never answers gives up once it was asked
// MaxResyncAsks times and the last ask went unanswered for
// ResyncRetryAfter; before that it does not (controls), so the pane keeps
// asking. It used to wait forever, holding Save and quit until their
// callers' timeouts.
func TestResyncGateGivesUp(t *testing.T) {
	var g ResyncGate

	t0 := time.Unix(1000, 0)

	if g.GaveUp(t0) {
		t.Fatal("gave up with no request")
	}

	g.Request("doc", t0)

	now := t0

	for range MaxResyncAsks - 1 {
		if g.GaveUp(now.Add(ResyncRetryAfter)) {
			t.Fatalf("gave up after %d asks, before MaxResyncAsks", g.asks)
		}

		now = now.Add(ResyncRetryAfter)
		if _, ok := g.Overdue(now); !ok {
			t.Fatalf("ask %d not overdue at %v", g.asks+1, now.Sub(t0))
		}
	}

	if _, ok := g.Overdue(now.Add(ResyncRetryAfter)); ok {
		t.Fatal("asked past MaxResyncAsks")
	}

	if g.GaveUp(now.Add(ResyncRetryAfter / 2)) {
		t.Fatal("gave up before the last ask's wait ended")
	}

	if !g.GaveUp(now.Add(ResyncRetryAfter)) {
		t.Fatal("did not give up after the last ask went unanswered")
	}

	if g.Release(); g.GaveUp(now.Add(time.Hour)) {
		t.Fatal("gave up after Release")
	}
}
