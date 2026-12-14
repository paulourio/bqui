//go:build darwin

package objc

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"bytes"
	"strings"
	"sync/atomic"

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
// does, for d or until stop reports true. It runs one turn at a time
// (runMode:beforeDate: returns after the first source it handles) and,
// when turns is not nil, counts the turns in *turns.
func runMainLoop(mode ID, d time.Duration, turns *int, stop func() bool) {
	rl := Msg(Cls("NSRunLoop"), "mainRunLoop")
	deadline := time.Now().Add(d)

	for time.Now().Before(deadline) && !stop() {
		WithPool(func() {
			until := Msg(Cls("NSDate"), "dateWithTimeIntervalSinceNow:", 0.02)
			Send[bool](rl, "runMode:beforeDate:", mode, until)
		})

		if turns != nil {
			*turns++
		}
	}
}

// resetPending empties the main queue for a test and again when it ends.
func resetPending(t *testing.T) {
	t.Helper()

	reset := func() {
		pendingMu.Lock()
		pending = nil
		pendingDropped = 0
		pendingSpace = nil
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

		runMainLoop(mode, 2*time.Second, nil, closed)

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

			runMainLoop(mode, nestedLoopFor, nil, func() bool { return false })

			order = append(order, "A returns")
		})
		Main(func() {
			order = append(order, "B")
			bWait = time.Since(start)
		})

		runMainLoop(mode, 2*time.Second, nil, func() bool { return len(order) == 3 })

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

			runMainLoop(mode, nestedLoopFor, nil, func() bool { return len(order) == 4 })

			order = append(order, "A returns")
		})
		Main(func() { order = append(order, "B") })
		Main(func() { order = append(order, "C") })

		runMainLoop(mode, 2*time.Second, nil, func() bool { return len(order) == 5 })

		want := []string{"A", "B", "C", "D", "A returns"}
		if !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})
}

// TestMainFromClosureRunsNextTurn: a closure X that queues Y gets Y on a
// later run-loop turn, as Main's doc promises, so AppKit's display and
// commit observers run between them (the ui package's "later" helpers rely
// on it).
func TestMainFromClosureRunsNextTurn(t *testing.T) {
	resetPending(t)

	WithPool(func() {
		mode := commonTestMode(t)
		turns := 0
		xTurn, yTurn := -1, -1

		Main(func() {
			xTurn = turns
			Main(func() { yTurn = turns })
		})

		runMainLoop(mode, 2*time.Second, &turns, func() bool { return yTurn >= 0 })

		if yTurn <= xTurn {
			t.Errorf("X ran in turn %d and Y, queued by X, in turn %d; want a later turn", xTurn, yTurn)
		}
	})
}

// TestMainSelfRequeueRunsOncePerTurn: a closure that queues itself runs
// once per run-loop turn, not in a loop inside one turn.
func TestMainSelfRequeueRunsOncePerTurn(t *testing.T) {
	resetPending(t)

	WithPool(func() {
		mode := commonTestMode(t)
		turns := 0
		runs := 0
		firstTurn := -1
		perFirstTurn := 0

		var step func()

		step = func() {
			if firstTurn < 0 {
				firstTurn = turns
			}

			if turns == firstTurn {
				perFirstTurn++
			}

			runs++
			if runs < 1000 {
				Main(step)
			}
		}

		Main(step)
		runMainLoop(mode, 5*time.Second, &turns, func() bool { return runs >= 1000 })

		if perFirstTurn > 1 {
			t.Errorf("%d runs in one turn, want 1", perFirstTurn)
		}

		if runs < 1000 {
			t.Errorf("%d of 1000 runs in %d turns", runs, turns)
		}
	})
}

// TestMainStressNoLostWakeup: many producers, some of whose closures run a
// nested run loop or queue another; every closure must run, each
// producer's in order, without a later Main to wake a stuck queue.
func TestMainStressNoLostWakeup(t *testing.T) {
	resetPending(t)

	pendingMu.Lock()
	origMax, origWarn := maxPending, warnPending
	maxPending, warnPending = 1<<22, 1<<22
	pendingMu.Unlock()

	t.Cleanup(func() {
		pendingMu.Lock()
		maxPending, warnPending = origMax, origWarn
		pendingMu.Unlock()
	})

	WithPool(func() {
		mode := commonTestMode(t)

		const (
			producers = 8
			each      = 4000
		)

		var (
			ran     atomic.Int64
			want    = int64(producers*each + producers*each/50)
			last    [producers]int
			badFIFO atomic.Int64
			wg      sync.WaitGroup
		)

		for p := range producers {
			last[p] = -1

			wg.Go(func() {
				for i := range each {
					Main(func() {
						if i != last[p]+1 {
							badFIFO.Add(1)
						}

						last[p] = i

						switch {
						case i%50 == 0:
							Main(func() { ran.Add(1) })
						case i%997 == 0:
							runMainLoop(mode, 3*time.Millisecond, nil, func() bool { return false })
						}

						ran.Add(1)
					})

					if i%200 == 0 {
						time.Sleep(time.Duration(i%7) * 100 * time.Microsecond)
					}
				}
			})
		}

		done := func() bool { return ran.Load() >= want }

		runMainLoop(mode, 20*time.Second, nil, done)
		wg.Wait()
		runMainLoop(mode, 2*time.Second, nil, done)

		pendingMu.Lock()
		left := len(pending)
		pendingMu.Unlock()

		if ran.Load() != want || badFIFO.Load() != 0 {
			t.Errorf("ran %d, want %d; FIFO breaks %d; %d left in queue", ran.Load(), want, badFIFO.Load(), left)
		}
	})
}

// TestMainSingleClosuresWithGaps: single closures from another goroutine,
// with idle gaps between them, each run without a later Main to wake them.
func TestMainSingleClosuresWithGaps(t *testing.T) {
	resetPending(t)

	WithPool(func() {
		mode := commonTestMode(t)

		for i := range 300 {
			done := make(chan struct{})

			go func() {
				if i%3 == 0 {
					time.Sleep(time.Duration(i%5) * 50 * time.Microsecond)
				}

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

			runMainLoop(mode, time.Second, nil, closed)

			if !closed() {
				t.Fatalf("closure %d did not run within 1s", i)
			}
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

// testCap and testReserve are the queue bounds the capQueue tests use.
const testCap, testReserve = 6, 2

// capQueue shrinks the main queue to testCap closures (testReserve more for the
// main thread), makes callers count as on the main thread or not, and
// detaches the queue from the run loop, so only the test's drainMain calls
// run closures. It returns the drop warnings written meanwhile.
func capQueue(t *testing.T, onMain bool, stall time.Duration) *syncBuffer {
	t.Helper()

	out := &syncBuffer{}

	pendingMu.Lock()
	origMax, origWarn, origReserve, origStall := maxPending, warnPending, mainReserve, stallDrop
	origOnMain, origOut, origSource, origRunLoop := onMainThread, dispatchWarnOut, mainSource, mainRunLoop
	maxPending, warnPending, mainReserve, stallDrop = testCap, testCap+testReserve+1, testReserve, stall
	onMainThread = func() bool { return onMain }
	dispatchWarnOut, mainSource, mainRunLoop = out, 0, 0
	pending, pendingDropped, pendingSpace = nil, 0, nil
	pendingWarned, pendingDropWarned, pendingSignaled = false, false, false
	pendingMu.Unlock()

	t.Cleanup(func() {
		pendingMu.Lock()
		maxPending, warnPending, mainReserve, stallDrop = origMax, origWarn, origReserve, origStall
		onMainThread, dispatchWarnOut, mainSource, mainRunLoop = origOnMain, origOut, origSource, origRunLoop
		pending, pendingDropped, pendingSpace = nil, 0, nil
		pendingWarned, pendingDropWarned, pendingSignaled = false, false, false
		pendingMu.Unlock()
	})

	return out
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *syncBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.b.Write(p)
}

func (w *syncBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.b.String()
}

func droppedCount() uint64 {
	pendingMu.Lock()
	defer pendingMu.Unlock()

	return pendingDropped
}

// queueN queues closures appending 1..n to *got and fails unless each is
// queued at once.
func queueN(t *testing.T, n int, got *[]int, mu *sync.Mutex) {
	t.Helper()

	for i := 1; i <= n; i++ {
		v := i
		if !MainQueued(func() { mu.Lock(); *got = append(*got, v); mu.Unlock() }) {
			t.Fatalf("closure %d under the cap was not queued", v)
		}
	}
}

func TestMainWaitsForSpaceOffMain(t *testing.T) {
	capQueue(t, false, 10*time.Second)

	var (
		mu  sync.Mutex
		got []int
	)

	queueN(t, 6, &got, &mu) // control: under the cap, no wait

	done := make(chan bool, 1)
	go func() { done <- MainQueued(func() { mu.Lock(); got = append(got, 7); mu.Unlock() }) }()

	select {
	case <-done:
		t.Fatal("the seventh closure did not wait at the cap")
	case <-time.After(100 * time.Millisecond):
	}

	if n := droppedCount(); n != 0 {
		t.Fatalf("dropped = %d while waiting, want 0", n)
	}

	drainMain(0)

	select {
	case ok := <-done:
		if !ok {
			t.Fatal("the waiting closure was dropped after the queue drained")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting closure did not get room after a drain")
	}

	drainMain(0)

	mu.Lock()
	defer mu.Unlock()

	if want := []int{1, 2, 3, 4, 5, 6, 7}; !slices.Equal(got, want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
}

func TestMainDropsWhenMainStalls(t *testing.T) {
	out := capQueue(t, false, 50*time.Millisecond)

	var (
		mu  sync.Mutex
		got []int
	)

	queueN(t, 6, &got, &mu)

	t0 := time.Now()
	if MainQueued(func() { mu.Lock(); got = append(got, 7); mu.Unlock() }) {
		t.Fatal("the seventh closure was queued with the main thread stalled")
	}

	if waited := time.Since(t0); waited < 50*time.Millisecond {
		t.Fatalf("dropped after %v, want at least the 50ms stall limit", waited)
	}

	if n := droppedCount(); n != 1 {
		t.Fatalf("dropped = %d, want 1", n)
	}

	if w := out.String(); !strings.Contains(w, "started no closure") || !strings.Contains(w, "limit=6") {
		t.Fatalf("warning = %q, want the stall drop with limit=6", w)
	}

	drainMain(0)

	mu.Lock()
	defer mu.Unlock()

	if want := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(got, want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
}

func TestMainOnMainThreadUsesReserve(t *testing.T) {
	out := capQueue(t, true, 10*time.Second)

	var (
		mu  sync.Mutex
		got []int
	)

	queueN(t, 8, &got, &mu) // 6 under the cap, 2 in the reserve, no wait

	t0 := time.Now()
	if MainQueued(func() { mu.Lock(); got = append(got, 9); mu.Unlock() }) {
		t.Fatal("a closure past the reserve was queued")
	}

	if waited := time.Since(t0); waited >= 50*time.Millisecond {
		t.Fatalf("a main-thread caller waited %v at the bound", waited)
	}

	if n := droppedCount(); n != 1 {
		t.Fatalf("dropped = %d, want 1", n)
	}

	if w := out.String(); !strings.Contains(w, "reserve full") || !strings.Contains(w, "limit=6+2") {
		t.Fatalf("warning = %q, want the reserve drop with limit=6+2", w)
	}

	drainMain(0)

	mu.Lock()
	defer mu.Unlock()

	if want := []int{1, 2, 3, 4, 5, 6, 7, 8}; !slices.Equal(got, want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
}

func TestTryMainNeverWaitsOffMain(t *testing.T) {
	out := capQueue(t, false, 10*time.Second)

	var (
		mu  sync.Mutex
		got []int
	)

	queueN(t, 5, &got, &mu)

	if !TryMain(func() { mu.Lock(); got = append(got, 6); mu.Unlock() }) {
		t.Fatal("control: TryMain under the cap was refused")
	}

	t0 := time.Now()
	if TryMain(func() { mu.Lock(); got = append(got, 7); mu.Unlock() }) {
		t.Fatal("TryMain queued past the cap")
	}

	if waited := time.Since(t0); waited >= 50*time.Millisecond {
		t.Fatalf("TryMain waited %v at the cap", waited)
	}

	if n := droppedCount(); n != 1 {
		t.Fatalf("dropped = %d, want 1", n)
	}

	if w := out.String(); !strings.Contains(w, "cannot wait") || !strings.Contains(w, "limit=6") {
		t.Fatalf("warning = %q, want the no-wait drop with limit=6", w)
	}

	drainMain(0)

	mu.Lock()
	defer mu.Unlock()

	if want := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(got, want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
}

// TestOfferMainRefusalIsNotADrop fills the queue and offers a closure 100
// times, as the stall watchdog does while the main thread is stuck: each
// offer is refused at once and none counts as a drop or logs. TryMain at
// the same bound still counts its refusal (control).
func TestOfferMainRefusalIsNotADrop(t *testing.T) {
	out := capQueue(t, false, 10*time.Second)

	var (
		mu  sync.Mutex
		got []int
	)

	queueN(t, 5, &got, &mu)

	if !OfferMain(func() { mu.Lock(); got = append(got, 6); mu.Unlock() }) {
		t.Fatal("control: OfferMain under the cap was refused")
	}

	t0 := time.Now()

	for range 100 {
		if OfferMain(func() { mu.Lock(); got = append(got, 7); mu.Unlock() }) {
			t.Fatal("OfferMain queued past the cap")
		}
	}

	if waited := time.Since(t0); waited >= 50*time.Millisecond {
		t.Fatalf("100 refused offers took %v, want no wait", waited)
	}

	if n := droppedCount(); n != 0 {
		t.Fatalf("dropped = %d after 100 refused offers, want 0", n)
	}

	if w := out.String(); w != "" {
		t.Fatalf("refused offers logged %q, want nothing", w)
	}

	if TryMain(func() {}) {
		t.Fatal("control: TryMain queued past the cap")
	}

	if n := droppedCount(); n != 1 {
		t.Fatalf("control: dropped = %d after one TryMain refusal, want 1", n)
	}

	drainMain(0)

	mu.Lock()
	defer mu.Unlock()

	if want := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(got, want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
}

// objc.Main called before initDispatch has set up the main source leaves
// no stale signal: once initDispatch completes, the queue drains.
func TestMainBeforeInitDispatchRunsOnceReady(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	cf, err := lib(coreFoundation)
	if err != nil {
		t.Fatal(err)
	}

	var (
		runInMode        func(mode uintptr, seconds float64, returnAfterSourceHandled bool) int32
		removeSource     func(rl, source, mode uintptr)
		sourceInvalidate func(source uintptr)
		cfRelease        func(cf uintptr)
	)

	purego.RegisterLibFunc(&runInMode, cf, "CFRunLoopRunInMode")
	purego.RegisterLibFunc(&removeSource, cf, "CFRunLoopRemoveSource")
	purego.RegisterLibFunc(&sourceInvalidate, cf, "CFRunLoopSourceInvalidate")
	purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")

	commonModes, err := Const(coreFoundation, "kCFRunLoopCommonModes")
	if err != nil {
		t.Fatal(err)
	}

	defaultMode, err := Const(coreFoundation, "kCFRunLoopDefaultMode")
	if err != nil {
		t.Fatal(err)
	}

	pendingMu.Lock()
	savedSource := mainSource
	savedRunLoop := mainRunLoop
	savedSignaled := pendingSignaled
	savedWarned := pendingWarned
	savedDropWarned := pendingDropWarned
	mainSource = 0
	mainRunLoop = 0
	pending = nil
	pendingDropped = 0
	pendingSignaled = false
	pendingWarned = false
	pendingDropWarned = false
	pendingMu.Unlock()

	var created []struct{ rl, src uintptr }

	defer func() {
		for _, c := range created {
			if c.src != 0 {
				removeSource(c.rl, c.src, uintptr(commonModes))
				sourceInvalidate(c.src)
				cfRelease(c.src)
			}
		}

		pendingMu.Lock()
		mainSource = savedSource
		mainRunLoop = savedRunLoop
		pending = nil
		pendingDropped = 0
		pendingSignaled = savedSignaled
		pendingWarned = savedWarned
		pendingDropWarned = savedDropWarned
		pendingMu.Unlock()
	}()

	curRL := cfRunLoopGetCurrent()

	// runUntil turns the run loop in 20 ms steps until done holds or 2 s
	// pass, as the other dispatch tests wait: a fixed handful of steps ran
	// out on a starved guest vCPU (0.16 s). On failure it returns the
	// queue's state for the message.
	runUntil := func(done func() bool) string {
		deadline := time.Now().Add(2 * time.Second)
		for !done() {
			if time.Now().After(deadline) {
				pendingMu.Lock()
				defer pendingMu.Unlock()

				return fmt.Sprintf("after 2 s: pendingSignaled=%v len(pending)=%d mainSource!=0=%v current run loop is main=%v",
					pendingSignaled, len(pending), mainSource != 0, curRL == cfRunLoopGetMain())
			}

			runInMode(uintptr(defaultMode), 0.02, true)
		}

		return ""
	}

	// Part A: Main() queued before initDispatchOn completes must be signaled by initDispatchOn.
	var order []int
	Main(func() { order = append(order, 1) })

	if err := initDispatchOn(curRL); err != nil {
		t.Fatalf("initDispatchOn (pre-queued): %v", err)
	}

	pendingMu.Lock()
	srcA, rlA := mainSource, mainRunLoop
	pendingMu.Unlock()

	created = append(created, struct{ rl, src uintptr }{rlA, srcA})

	state := runUntil(func() bool { return len(order) == 1 })

	if !slices.Equal(order, []int{1}) {
		t.Fatalf("pre-initDispatch closure not drained: order=%v, want [1]; %s", order, state)
	}

	// Part B: Main() queued while mainSource == 0, then mainSource/mainRunLoop
	// become visible, then a second Main() runs: queue must not wedge.
	pendingMu.Lock()
	mainSource = 0
	mainRunLoop = 0
	pendingSignaled = false
	pendingMu.Unlock()

	order = nil
	Main(func() { order = append(order, 1) })

	pendingMu.Lock()
	mainSource = srcA
	mainRunLoop = rlA
	pendingMu.Unlock()

	Main(func() { order = append(order, 2) })

	state = runUntil(func() bool { return len(order) == 2 })

	if !slices.Equal(order, []int{1, 2}) {
		t.Fatalf("late publication wedged queue: order=%v, want [1 2]; %s", order, state)
	}

	// Part C: Concurrent Main() producers racing with initDispatchOn().
	pendingMu.Lock()
	mainSource = 0
	mainRunLoop = 0
	pendingSignaled = false
	pendingMu.Unlock()

	const n = 32
	var (
		mu    sync.Mutex
		count int
		wg    sync.WaitGroup
	)

	for range n {
		wg.Go(func() {
			Main(func() {
				mu.Lock()
				count++
				mu.Unlock()
			})
		})
	}

	if err := initDispatchOn(curRL); err != nil {
		t.Fatalf("initDispatchOn (concurrent): %v", err)
	}

	pendingMu.Lock()
	srcC, rlC := mainSource, mainRunLoop
	pendingMu.Unlock()

	created = append(created, struct{ rl, src uintptr }{rlC, srcC})

	wg.Wait()

	state = runUntil(func() bool {
		mu.Lock()
		defer mu.Unlock()

		return count == n
	})

	mu.Lock()
	got := count
	mu.Unlock()

	if got != n {
		t.Fatalf("concurrent pre-init Main drained %d/%d closures; %s", got, n, state)
	}
}

// When a closure panics inside drainMain, the closures queued after it in
// the same batch stay pending and run on the next pass.
func TestMainPanicKeepsRestOfBatch(t *testing.T) {
	resetPending(t)

	var ran2 bool
	Main(func() { panic("boom") })
	Main(func() { ran2 = true })

	func() {
		defer func() { _ = recover() }()
		drainMain(0)
	}()

	drainMain(0)
	if !ran2 {
		t.Fatal("panic in first closure permanently dropped remaining co-batched closures")
	}
}
