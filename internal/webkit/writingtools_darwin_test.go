//go:build darwin

package webkit

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

// writingToolsWait bounds each wait of TestWritingToolsRechecksViewClosedMeanwhile:
// a throwaway lives at most 2 s, and a check runs 0.5 s after a close.
const writingToolsWait = 5 * time.Second

// waitMain polls cond on the main thread until it holds or the deadline
// passes.
func waitMain(t *testing.T, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(writingToolsWait); ; {
		var ok bool

		onMain(t, func() { ok = cond() })

		if ok {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("after %v: %s", writingToolsWait, what)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// Two web views close 0.1 s apart while Writing Tools is up and holds
// them. The first gets a throwaway window; the second closes while that
// one lives, so it is remembered and, once the first throwaway closes,
// checked again: still held, it gets a throwaway of its own.
func TestWritingToolsRechecksViewClosedMeanwhile(t *testing.T) {
	var gone1, gone2 atomic.Bool

	onMain(t, func() {
		prev := writingToolsShown
		writingToolsShown = func() bool { return true }

		t.Cleanup(func() { onMain(t, func() { writingToolsShown = prev }) })
	})

	// Whatever happens, both views count as gone at the end, so every
	// throwaway closes.
	defer func() {
		gone1.Store(true)
		gone2.Store(true)
		waitMain(t, "a throwaway window is still open", func() bool { return throwawayWin == objc.Nil })
	}()

	onMain(t, func() { releaseHeldAfterClose(&gone1) })
	time.Sleep(100 * time.Millisecond)
	onMain(t, func() { releaseHeldAfterClose(&gone2) })

	var first objc.ID

	waitMain(t, "no throwaway window for the first view", func() bool {
		first = throwawayWin

		return first != objc.Nil
	})

	waitMain(t, "the second view, closed while the throwaway lived, was not remembered", func() bool {
		return len(heldWhileThrowaway) == 1
	})

	gone1.Store(true) // the first view goes: its throwaway closes

	waitMain(t, "the first throwaway did not close", func() bool { return throwawayWin != first })

	waitMain(t, "the second view, still held, got no throwaway after the first one closed", func() bool {
		return throwawayWin != objc.Nil
	})
}
