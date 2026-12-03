package editor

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
// A ResyncGate is not safe for concurrent use; the editor pane uses it on
// the main thread only.
type ResyncGate struct {
	pending bool
	doc     string
	held    []func()
}

// Request records that doc's text is out of step and reports whether Go
// must ask the page for it now: when no request is in flight, or the one
// in flight is for another document.
func (g *ResyncGate) Request(doc string) bool {
	if g.pending && g.doc == doc {
		return false
	}

	g.pending, g.doc = true, doc

	return true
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

	return held
}
