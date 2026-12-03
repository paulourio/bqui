package editor

import (
	"slices"
	"testing"
)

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

	if !g.Request("q1") {
		t.Fatal("the first Request did not ask the page")
	}

	if g.Request("q1") {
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

	if !g.Request("") {
		t.Fatal("Request for an empty document key did not ask the page")
	}

	if g.Request("") {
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

	g.Request("q1")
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

	g.Request("q1")

	if !g.Request("q2") {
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

	g.Request("q1")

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
