//go:build darwin

package objc

import (
	"slices"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

func TestMainDrainsInCommonModes(t *testing.T) {
	cf, err := lib(coreFoundation)
	if err != nil {
		t.Fatal(err)
	}

	var addCommonMode func(rl, mode uintptr)
	purego.RegisterLibFunc(&addCommonMode, cf, "CFRunLoopAddCommonMode")

	WithPool(func() {
		mode := String("BQUITestCommonTrackingMode")
		addCommonMode(mainRunLoop, uintptr(mode))

		done := make(chan struct{})

		go func() {
			time.Sleep(10 * time.Millisecond)
			Main(func() { close(done) })
		}()

		rl := Msg(Cls("NSRunLoop"), "mainRunLoop")
		deadline := time.Now().Add(2 * time.Second)

		for time.Now().Before(deadline) {
			select {
			case <-done:
				return
			default:
			}

			until := Msg(Cls("NSDate"), "dateWithTimeIntervalSinceNow:", 0.05)
			Send[bool](rl, "runMode:beforeDate:", mode, until)
		}

		select {
		case <-done:
		default:
			t.Fatal("objc.Main did not drain in custom kCFRunLoopCommonModes mode")
		}
	})
}

func TestMainTimeSlicingPreservesFIFOAndReleasesBackingArray(t *testing.T) {
	pendingMu.Lock()
	origBudget := drainBudget
	drainBudget = 5 * time.Millisecond
	pending = nil
	pendingDropped = 0
	pendingMu.Unlock()

	defer func() {
		pendingMu.Lock()
		drainBudget = origBudget
		pending = nil
		pendingDropped = 0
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
