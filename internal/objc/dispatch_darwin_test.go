//go:build darwin

package objc

import (
	"slices"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

// commonTestMode registers a run loop mode in kCFRunLoopCommonModes, as
// AppKit's menu-tracking and modal-panel modes are, and returns its name.
// Call it inside a pool.
func commonTestMode(t *testing.T) ID {
	t.Helper()

	cf, err := lib(coreFoundation)
	if err != nil {
		t.Fatal(err)
	}

	var addCommonMode func(rl, mode uintptr)
	purego.RegisterLibFunc(&addCommonMode, cf, "CFRunLoopAddCommonMode")

	mode := String("BQUITestCommonTrackingMode")
	addCommonMode(mainRunLoop, uintptr(mode))

	return mode
}

// runMainLoop runs the main run loop in mode, as a menu's tracking loop
// does, for d or until stop reports true.
func runMainLoop(mode ID, d time.Duration, stop func() bool) {
	rl := Msg(Cls("NSRunLoop"), "mainRunLoop")
	deadline := time.Now().Add(d)

	for time.Now().Before(deadline) && !stop() {
		WithPool(func() {
			until := Msg(Cls("NSDate"), "dateWithTimeIntervalSinceNow:", 0.02)
			Send[bool](rl, "runMode:beforeDate:", mode, until)
		})
	}
}

// resetPending empties the main queue for a test and again when it ends.
func resetPending(t *testing.T) {
	t.Helper()

	reset := func() {
		pendingMu.Lock()
		pending = nil
		pendingDropped = 0
		pendingMu.Unlock()
	}

	reset()
	t.Cleanup(reset)
}

func TestMainDrainsInCommonModes(t *testing.T) {
	WithPool(func() {
		mode := commonTestMode(t)
		done := make(chan struct{})

		go func() {
			time.Sleep(10 * time.Millisecond)
			Main(func() { close(done) })
		}()

		closed := func() bool {
			select {
			case <-done:
				return true
			default:
				return false
			}
		}

		runMainLoop(mode, 2*time.Second, closed)

		if !closed() {
			t.Fatal("objc.Main did not drain in custom kCFRunLoopCommonModes mode")
		}
	})
}

// nestedLoopFor is how long a closure in the tests below runs a nested run
// loop, as an open menu or a modal panel does.
const nestedLoopFor = 300 * time.Millisecond

// TestMainRunsQueuedClosuresDuringNestedRunLoop queues A, which runs a
// nested run loop, and B right behind it, so one drain pass sees both. B
// must run while A's loop runs, as the stall watchdog's ping must run
// while a closure holds a context menu open.
func TestMainRunsQueuedClosuresDuringNestedRunLoop(t *testing.T) {
	resetPending(t)

	WithPool(func() {
		mode := commonTestMode(t)

		var (
			order []string
			start time.Time
			bWait time.Duration
		)

		Main(func() {
			order = append(order, "A")
			start = time.Now()

			runMainLoop(mode, nestedLoopFor, func() bool { return false })

			order = append(order, "A returns")
		})
		Main(func() {
			order = append(order, "B")
			bWait = time.Since(start)
		})

		runMainLoop(mode, 2*time.Second, func() bool { return len(order) == 3 })

		want := []string{"A", "B", "A returns"}
		if !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v (B must run inside A's nested run loop)", order, want)
		}

		if bWait > nestedLoopFor/2 {
			t.Errorf("B waited %v inside A's %v nested run loop", bWait, nestedLoopFor)
		}
	})
}

// TestMainKeepsFIFOAcrossNestedRunLoop: A queues D, then runs a nested run
// loop; B and C, queued before D, must still start before D.
func TestMainKeepsFIFOAcrossNestedRunLoop(t *testing.T) {
	resetPending(t)

	WithPool(func() {
		mode := commonTestMode(t)

		var order []string

		Main(func() {
			order = append(order, "A")
			Main(func() { order = append(order, "D") })

			runMainLoop(mode, nestedLoopFor, func() bool { return len(order) == 4 })

			order = append(order, "A returns")
		})
		Main(func() { order = append(order, "B") })
		Main(func() { order = append(order, "C") })

		runMainLoop(mode, 2*time.Second, func() bool { return len(order) == 5 })

		want := []string{"A", "B", "C", "D", "A returns"}
		if !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})
}

func TestMainTimeSlicingPreservesFIFOAndReleasesBackingArray(t *testing.T) {
	resetPending(t)

	pendingMu.Lock()
	origBudget := drainBudget
	drainBudget = 5 * time.Millisecond
	pendingMu.Unlock()

	defer func() {
		pendingMu.Lock()
		drainBudget = origBudget
		pendingMu.Unlock()
	}()

	var order []int

	Main(func() {
		order = append(order, 1)
		time.Sleep(10 * time.Millisecond)
	})
	Main(func() { order = append(order, 2) })
	Main(func() { order = append(order, 3) })

	// First drainMain slice should stop after closure 1 exceeds the 5 ms budget,
	// leaving 2 and 3 re-queued in FIFO order.
	drainMain(0)

	if !slices.Equal(order, []int{1}) {
		t.Fatalf("after first slice: order = %v, want [1]", order)
	}

	pendingMu.Lock()
	rem := len(pending)
	pendingMu.Unlock()

	if rem != 2 {
		t.Fatalf("remaining pending = %d, want 2", rem)
	}

	// Second slice drains the remaining closures and releases pending to nil.
	drainMain(0)

	if !slices.Equal(order, []int{1, 2, 3}) {
		t.Fatalf("after second slice: order = %v, want [1 2 3]", order)
	}

	pendingMu.Lock()
	isNil := pending == nil
	pendingMu.Unlock()

	if !isNil {
		t.Error("pending slice was not reset to nil after full drain")
	}
}

func TestMainPendingCapDropsOverflow(t *testing.T) {
	pendingMu.Lock()
	origMax, origWarn := maxPending, warnPending
	maxPending, warnPending = 6, 4
	pending = nil
	pendingDropped = 0
	pendingWarned = false
	pendingDropWarned = false
	pendingMu.Unlock()

	defer func() {
		pendingMu.Lock()
		maxPending, warnPending = origMax, origWarn
		pending = nil
		pendingDropped = 0
		pendingWarned = false
		pendingDropWarned = false
		pendingMu.Unlock()
	}()

	var got []int

	for i := range 10 {
		v := i
		Main(func() { got = append(got, v) })
	}

	pendingMu.Lock()
	qlen, dropped := len(pending), pendingDropped
	pendingMu.Unlock()

	if qlen != 6 || dropped != 4 {
		t.Fatalf("pending len=%d dropped=%d, want 6 and 4", qlen, dropped)
	}

	drainMain(0)

	want := []int{0, 1, 2, 3, 4, 5}
	if !slices.Equal(got, want) {
		t.Fatalf("drained order = %v, want %v", got, want)
	}
}
