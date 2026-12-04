package lineageview

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/lineage"
)

// fakeClock runs timers by hand.
type fakeClock struct {
	now    time.Duration
	timers []*fakeTimer
	stops  int
}

type fakeTimer struct {
	at      time.Duration
	fn      func()
	stopped bool
}

func (c *fakeClock) after(d time.Duration, fn func()) func() {
	tm := &fakeTimer{at: c.now + d, fn: fn}
	c.timers = append(c.timers, tm)

	return func() { tm.stopped = true; c.stops++ }
}

func (c *fakeClock) advance(d time.Duration) {
	c.now += d

	for _, tm := range c.timers {
		if !tm.stopped && tm.fn != nil && tm.at <= c.now {
			fn := tm.fn
			tm.fn = nil
			fn()
		}
	}
}

func (c *fakeClock) pending() int {
	n := 0

	for _, tm := range c.timers {
		if !tm.stopped && tm.fn != nil {
			n++
		}
	}

	return n
}

// unparsed is a scene whose build skipped n statements.
func unparsed(n int) *Scene {
	sc, _ := NewScene(lineage.Graph{
		Out:   []int32{0},
		Notes: lineage.Notes{Unparsed: n, FirstUnparsed: lineage.Pos{Line: 14, Column: 1}},
	}, time.Unix(int64(n), 0), 0, "")

	return sc
}

func TestTrackerGreysAfterTheDelay(t *testing.T) {
	var c fakeClock

	fired := 0
	tr := NewTracker(c.after, 0, func() { fired++ })

	good := unparsed(0)
	if sh := tr.Apply(good); sh.Scene != good || sh.Stale {
		t.Fatalf("good scene shown as %+v", sh)
	}

	broken := unparsed(1)
	if sh := tr.Apply(broken); sh.Scene != good || sh.Stale || sh.Line != 14 {
		t.Fatalf("broken scene shows %+v, want the good one, not grey, line 14", sh)
	}

	// One armed timer at most: a second broken scene does not re-arm.
	tr.Apply(unparsed(2))

	if c.pending() != 1 {
		t.Fatalf("%d timers armed", c.pending())
	}

	c.advance(StaleDelay - time.Millisecond)

	if tr.Shown().Stale {
		t.Fatal("grey before the delay")
	}

	c.advance(time.Millisecond)

	if sh := tr.Shown(); !sh.Stale || sh.Scene != good || fired != 1 {
		t.Fatalf("after the delay: %+v, fired %d", sh, fired)
	}

	if sh := tr.Shown(); sh.Since != good.Built || sh.Line != 14 {
		t.Errorf("grey since %v at line %d", sh.Since, sh.Line)
	}

	// A fix after the delay clears the grey.
	fixed := unparsed(0)
	if sh := tr.Apply(fixed); sh.Stale || sh.Scene != fixed {
		t.Errorf("fixed scene shows %+v", sh)
	}
}

func TestTrackerFixBeforeTheDelay(t *testing.T) {
	var c fakeClock

	tr := NewTracker(c.after, time.Second, nil)
	tr.Apply(unparsed(0))
	tr.Apply(unparsed(1))
	tr.Apply(unparsed(0))

	if c.stops != 1 || c.pending() != 0 || tr.Armed() {
		t.Fatalf("stops %d, pending %d", c.stops, c.pending())
	}

	c.advance(time.Hour)

	if tr.Shown().Stale {
		t.Error("grey after a fix")
	}
}

// The baseline: a document that always holds one statement bqlang cannot
// parse keeps updating (1 → 1); 1 → 2 is broken.
func TestTrackerBaseline(t *testing.T) {
	var c fakeClock

	tr := NewTracker(c.after, 0, nil)

	// No good scene yet: the partial scene shows, never grey.
	first := unparsed(1)
	if sh := tr.Apply(first); sh.Scene != first || sh.Stale || c.pending() != 0 {
		t.Fatalf("first partial scene: %+v, %d timers", sh, c.pending())
	}

	tr.Apply(unparsed(0))

	same, worse := unparsed(1), unparsed(2)

	tr.Apply(same) // 0 → 1 is broken against the good scene with 0

	if c.pending() != 1 {
		t.Fatalf("0 → 1 armed %d timers", c.pending())
	}

	tr.Stop()

	if c.pending() != 0 || tr.Shown().Scene != nil {
		t.Fatalf("Stop left %d timers, scene %v", c.pending(), tr.Shown().Scene)
	}

	tr.Apply(same) // baseline 1

	if sh := tr.Apply(unparsed(1)); sh.Stale || c.pending() != 0 {
		t.Errorf("1 → 1 is broken: %+v, %d timers", sh, c.pending())
	}

	if tr.Apply(worse); c.pending() != 1 {
		t.Errorf("1 → 2 armed %d timers", c.pending())
	}
}

// A timer that fires after Stop, through a post that was already queued,
// changes nothing.
func TestTrackerLateTimer(t *testing.T) {
	var fn func()

	tr := NewTracker(func(_ time.Duration, f func()) func() { fn = f; return func() {} }, 0, nil)
	tr.Apply(unparsed(0))
	tr.Apply(unparsed(1))
	tr.Stop()
	tr.Apply(unparsed(0))
	fn()

	if tr.Shown().Stale {
		t.Error("a late timer greyed the graph")
	}
}
