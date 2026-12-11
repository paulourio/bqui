//go:build darwin

package objc

import (
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/ebitengine/purego"
)

// P2-46 (S6-2): Calling objc.Main(fn) before initDispatch() finishes setting
// mainSource must not set pendingSignaled or leave the queue permanently wedged
// once initDispatch() completes.
func TestMainBeforeInitDispatchWedgesQueue(t *testing.T) {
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

	for range 5 {
		if len(order) == 1 {
			break
		}
		runInMode(uintptr(defaultMode), 0.02, true)
	}

	if !slices.Equal(order, []int{1}) {
		t.Fatalf("pre-initDispatch closure not drained: order=%v, want [1]", order)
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

	for range 5 {
		if len(order) == 2 {
			break
		}
		runInMode(uintptr(defaultMode), 0.02, true)
	}

	if !slices.Equal(order, []int{1, 2}) {
		t.Fatalf("late publication wedged queue: order=%v, want [1 2]", order)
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

	for range 20 {
		mu.Lock()
		done := count == n
		mu.Unlock()
		if done {
			break
		}
		runInMode(uintptr(defaultMode), 0.02, true)
	}

	mu.Lock()
	got := count
	mu.Unlock()

	if got != n {
		t.Fatalf("concurrent pre-init Main drained %d/%d closures", got, n)
	}
}

// Regression guard: if closure i panics inside drainMain, co-batched closures
// queued after it must remain in pending and run on the next pass.
func TestMainPanicDropsRemainingBatch(t *testing.T) {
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
