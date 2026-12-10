//go:build darwin

package objc

import "testing"

// P2-46 (S6-2): Calling objc.Main(fn) before initDispatch() finishes setting
// mainSource must not set pendingSignaled or leave the queue permanently wedged
// once initDispatch() completes.
func TestMainBeforeInitDispatchWedgesQueue(t *testing.T) {
	pendingMu.Lock()
	savedSource := mainSource
	savedRunLoop := mainRunLoop
	savedSignaled := pendingSignaled
	savedWarned := pendingWarned
	savedDropWarned := pendingDropWarned
	mainSource = 0
	pending = nil
	pendingDropped = 0
	pendingSignaled = false
	pendingWarned = false
	pendingDropWarned = false
	pendingMu.Unlock()

	defer func() {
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

	var ran1, ran2 bool

	// Simulated pre-Load() call: len(pending) becomes 1, signalMain() sees mainSource == 0.
	Main(func() { ran1 = true })

	// Simulated initDispatch() completion: assigns mainSource without signaling pending > 0.
	pendingMu.Lock()
	mainSource = savedSource
	pendingMu.Unlock()

	// Subsequent call after Load() must still signal and drain both closures.
	Main(func() { ran2 = true })

	WithPool(func() {
		rl := Msg(Cls("NSRunLoop"), "mainRunLoop")
		mode, err := Const(Foundation, "NSDefaultRunLoopMode")
		if err != nil || mode == Nil {
			mode = String("kCFRunLoopDefaultMode")
		}
		for range 5 {
			until := Msg(Cls("NSDate"), "dateWithTimeIntervalSinceNow:", 0.01)
			Send[bool](rl, "runMode:beforeDate:", mode, until)
		}
	})

	if !ran1 || !ran2 {
		t.Fatalf("main queue permanently wedged: ran1=%v ran2=%v (pending len=%d)", ran1, ran2, len(pending))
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
