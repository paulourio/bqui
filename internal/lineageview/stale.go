package lineageview

import (
	"time"
)

// StaleDelay is how long a broken build waits before the last good graph
// turns grey.
const StaleDelay = 2 * time.Second

// Shown is what the canvas shows after a build.
type Shown struct {
	Scene *Scene
	// Stale greys Scene out: the newest build has more statements that do
	// not parse than Scene, and has had for the delay.
	Stale bool
	// Since is when Scene was built (the time the stale banner names).
	Since time.Time
	// Line is where the newest build's first unparsed statement starts.
	Line int32
}

// Tracker decides which scene shows while the SQL is being edited (see
// docs/lineage.md, Broken SQL). A scene is broken when some statement
// does not parse and it has more such statements than the last good
// scene, so a script that always holds one statement bqlang cannot read
// keeps updating. A broken scene keeps the last good one on screen and
// arms one timer; when it fires and the newest scene is still broken,
// the good one goes grey. The next scene that is not broken clears it.
// With no good scene yet, the newest scene shows as it is. Main thread
// only; at most one timer is armed at a time.
type Tracker struct {
	after func(time.Duration, func()) (stop func())
	delay time.Duration
	fire  func()

	good, newest *Scene
	stop         func() // the armed timer's, nil when none
	armed        uint64 // bumped on every arm and disarm: a late timer is ignored
	stale        bool
}

// NewTracker makes a tracker that arms its timer with after, which runs
// fn on the main thread after d; fire is called (on the main thread)
// when the grey state changes because of the timer. delay ≤ 0 uses
// StaleDelay.
func NewTracker(after func(d time.Duration, fn func()) (stop func()), delay time.Duration, fire func()) *Tracker {
	if delay <= 0 {
		delay = StaleDelay
	}

	return &Tracker{after: after, delay: delay, fire: fire}
}

// SetDelay changes the delay for timers armed from now on (smoke runs).
func (t *Tracker) SetDelay(d time.Duration) {
	if d > 0 {
		t.delay = d
	}
}

// broken reports whether sc is a step back from the good scene.
func (t *Tracker) broken(sc *Scene) bool {
	u := sc.G.Notes.Unparsed

	return u > 0 && t.good != nil && u > t.good.G.Notes.Unparsed
}

// Apply takes a new scene and returns what to show.
func (t *Tracker) Apply(sc *Scene) Shown {
	t.newest = sc

	if !t.broken(sc) {
		t.disarm()
		t.good, t.stale = sc, false

		return t.Shown()
	}

	if t.stop == nil && !t.stale {
		t.armed++
		id := t.armed
		t.stop = t.after(t.delay, func() { t.timeout(id) })
	}

	return t.Shown()
}

// timeout runs when the timer fires.
func (t *Tracker) timeout(id uint64) {
	if id != t.armed || t.stop == nil {
		return // disarmed after the timer fired
	}

	t.stop = nil

	if t.newest != nil && t.broken(t.newest) && !t.stale {
		t.stale = true

		if t.fire != nil {
			t.fire()
		}
	}
}

// Shown is what to show now.
func (t *Tracker) Shown() Shown {
	if t.good == nil {
		return Shown{Scene: t.newest, Since: built(t.newest), Line: firstUnparsed(t.newest)}
	}

	return Shown{Scene: t.good, Stale: t.stale, Since: t.good.Built, Line: firstUnparsed(t.newest)}
}

// Armed reports whether a timer is pending (tests).
func (t *Tracker) Armed() bool { return t.stop != nil }

// Stop cancels the timer and forgets every scene (the surfaces hid, or
// lineage was switched off).
func (t *Tracker) Stop() {
	t.disarm()
	t.good, t.newest, t.stale = nil, nil, false
}

func (t *Tracker) disarm() {
	if t.stop != nil {
		t.stop()
		t.stop = nil
		t.armed++
	}
}

func built(sc *Scene) time.Time {
	if sc == nil {
		return time.Time{}
	}

	return sc.Built
}

func firstUnparsed(sc *Scene) int32 {
	if sc == nil || sc.G.Notes.Unparsed == 0 {
		return 0
	}

	return sc.G.Notes.FirstUnparsed.Line
}
