package editor

import "time"

// MaxHeldFlushes bounds the flush callbacks a ResyncGate holds. Past it a
// callback runs at once, with the text Go has: the same outcome as its
// caller's own timeout, which every caller of a flush already sets.
const MaxHeldFlushes = 64

// ResyncGate tracks Go's request for the page's whole text after a
// change report did not apply (app message "resendText"), and holds the
// flush callbacks (Save, quit, close, Run Again) that arrive meanwhile,
// so they do not act on a copy that is out of step. A request ends when
// the page answers it ("resent"), when any full report arrives (the
// mirror is in step again), or when the page reloads.
//
// The pending state has its own flag: a document key may be empty.
//
// An answer may be lost (an exception in the page, a dropped message), so
// a request is asked again when ResyncRetryAfter passes without one, or
// after resyncRetryFails more deltas failed meanwhile, at most
// MaxResyncAsks times in all; past that the gate waits for a full report
// or a page load.
//
// A ResyncGate is not safe for concurrent use; the editor pane uses it on
// the main thread only.
type ResyncGate struct {
	pending bool
	doc     string
	held    []func()

	askedAt     time.Time // when the page was last asked
	asks, fails int       // asks so far; deltas failed since the last ask
}

// Retry bounds for a request the page does not answer.
const (
	ResyncRetryAfter = 2 * time.Second
	resyncRetryFails = 4
	MaxResyncAsks    = 3
)

// Request records that doc's text is out of step at now and reports
// whether Go must ask the page for it: when no request is in flight, the
// one in flight is for another document, or the one in flight is to be
// asked again (see ResyncGate).
func (g *ResyncGate) Request(doc string, now time.Time) bool {
	if g.pending && g.doc == doc {
		g.fails++
		if g.fails < resyncRetryFails && now.Sub(g.askedAt) < ResyncRetryAfter {
			return false
		}

		return g.askAgain(now)
	}

	g.pending, g.doc = true, doc
	g.askedAt, g.asks, g.fails = now, 1, 0

	return true
}

// Overdue reports whether the request in flight went unanswered for
// ResyncRetryAfter at now and is to be asked again, and for which
// document. The pane calls it from a timer, as no delta may come.
func (g *ResyncGate) Overdue(now time.Time) (string, bool) {
	if !g.pending || now.Sub(g.askedAt) < ResyncRetryAfter || !g.askAgain(now) {
		return "", false
	}

	return g.doc, true
}

func (g *ResyncGate) askAgain(now time.Time) bool {
	if g.asks >= MaxResyncAsks {
		return false
	}

	g.askedAt, g.asks, g.fails = now, g.asks+1, 0

	return true
}

// GaveUp reports whether the request in flight was asked MaxResyncAsks
// times and the last ask went unanswered for ResyncRetryAfter at now: the
// page will not answer it (a document whose text is over the web view's
// message limit, say). The pane then releases the held callbacks, so
// Save, quit and Run Again act on the text Go has instead of waiting on
// their own timeouts, and says the text is out of step.
func (g *ResyncGate) GaveUp(now time.Time) bool {
	return g.pending && g.asks >= MaxResyncAsks && now.Sub(g.askedAt) >= ResyncRetryAfter
}

// Pending reports whether a request is in flight.
func (g *ResyncGate) Pending() bool { return g.pending }

// Hold keeps done until the request in flight ends and reports true. With
// no request in flight, or MaxHeldFlushes callbacks already held, it
// reports false: the caller runs done now.
func (g *ResyncGate) Hold(done func()) bool {
	if !g.pending || len(g.held) >= MaxHeldFlushes {
		return false
	}

	g.held = append(g.held, done)

	return true
}

// Answered ends the request for doc (the page's answer) and returns the
// callbacks to run, in the order they were held. An answer for another
// document, one Go asked about before, changes nothing.
func (g *ResyncGate) Answered(doc string) []func() {
	if !g.pending || doc != g.doc {
		return nil
	}

	return g.Release()
}

// Release ends any request in flight (a full report arrived, or the page
// reloaded) and returns the callbacks to run.
func (g *ResyncGate) Release() []func() {
	held := g.held
	g.pending, g.doc, g.held = false, "", nil
	g.asks, g.fails = 0, 0

	return held
}
