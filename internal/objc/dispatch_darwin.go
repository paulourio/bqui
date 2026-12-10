//go:build darwin

package objc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"structs"
	"sync"
	"time"

	"github.com/ebitengine/purego"
)

const (
	coreFoundation = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"

	// defaultMaxPending caps queued objc.Main closures so a stalled main thread
	// cannot grow pending without bound.
	defaultMaxPending  = 4096
	defaultWarnPending = 1024

	// defaultDrainBudget limits a single run-loop turn's drainMain execution so
	// bursts of queued closures yield back to AppKit event handling and drawing.
	defaultDrainBudget = 8 * time.Millisecond
)

// cfRunLoopSourceContext mirrors CoreFoundation's CFRunLoopSourceContext (version 0)
// on 64-bit Darwin.
type cfRunLoopSourceContext struct {
	_               structs.HostLayout
	version         int64
	info            uintptr
	retain          uintptr
	release         uintptr
	copyDescription uintptr
	equal           uintptr
	hash            uintptr
	schedule        uintptr
	cancel          uintptr
	perform         uintptr
}

// Main-thread dispatch uses one purego callback (drainTramp) wired to a
// version-0 CFRunLoopSource added to the main run loop in kCFRunLoopCommonModes.
// Using kCFRunLoopCommonModes ensures queued closures (and WatchStalls pings)
// still drain while AppKit tracks an open NSMenu (NSEventTrackingRunLoopMode)
// or modal panel, unlike _dispatch_main_q.
var (
	mainRunLoop uintptr
	mainSource  uintptr
	drainTramp  uintptr
	trampOnce   sync.Once

	cfRunLoopGetMain      func() uintptr
	cfRunLoopGetCurrent   func() uintptr
	cfRunLoopSourceCreate func(allocator uintptr, order int64, ctx *cfRunLoopSourceContext) uintptr
	cfRunLoopAddSource    func(rl, source, mode uintptr)
	cfRunLoopSourceSignal func(source uintptr)
	cfRunLoopWakeUp       func(rl uintptr)

	pendingMu         sync.Mutex
	pending           []func()
	pendingDropped    uint64
	pendingWarned     bool
	pendingDropWarned bool
	// pendingSignaled is set when mainSource is, or is about to be,
	// signaled after the last drainMain began, so a later drain pass will
	// run what is queued.
	pendingSignaled bool
	// pendingPopped counts the closures drainMain has taken off the queue.
	// A pass runs only closures queued before it began: the first
	// pendingPopped+len(pending) at its start.
	pendingPopped uint64

	maxPending  = defaultMaxPending
	warnPending = defaultWarnPending
	drainBudget = defaultDrainBudget

	// dispatchWarnOut receives queue backlog and drop warnings (os.Stderr,
	// which internal/logs redirects to bqui.log on fd 2).
	dispatchWarnOut io.Writer = os.Stderr
)

var errRunLoopSource = errors.New("objc: CFRunLoopSourceCreate returned nil")

func initDispatch() error {
	if err := registerDispatchCF(); err != nil {
		return err
	}

	return initDispatchOn(cfRunLoopGetMain())
}

func registerDispatchCF() error {
	cf, err := lib(coreFoundation)
	if err != nil {
		return err
	}

	purego.RegisterLibFunc(&cfRunLoopGetMain, cf, "CFRunLoopGetMain")
	purego.RegisterLibFunc(&cfRunLoopGetCurrent, cf, "CFRunLoopGetCurrent")
	purego.RegisterLibFunc(&cfRunLoopSourceCreate, cf, "CFRunLoopSourceCreate")
	purego.RegisterLibFunc(&cfRunLoopAddSource, cf, "CFRunLoopAddSource")
	purego.RegisterLibFunc(&cfRunLoopSourceSignal, cf, "CFRunLoopSourceSignal")
	purego.RegisterLibFunc(&cfRunLoopWakeUp, cf, "CFRunLoopWakeUp")

	return nil
}

func initDispatchOn(rl uintptr) error {
	commonModes, err := Const(coreFoundation, "kCFRunLoopCommonModes")
	if err != nil {
		return fmt.Errorf("objc: kCFRunLoopCommonModes: %w", err)
	}

	trampOnce.Do(func() {
		drainTramp = purego.NewCallback(drainMain)
	})

	ctx := cfRunLoopSourceContext{
		version: 0,
		perform: drainTramp,
	}

	src := cfRunLoopSourceCreate(0, 0, &ctx)
	if src == 0 {
		return errRunLoopSource
	}

	cfRunLoopAddSource(rl, src, uintptr(commonModes))

	pendingMu.Lock()
	mainRunLoop = rl
	mainSource = src
	signal := len(pending) > 0 && !pendingSignaled
	if signal {
		pendingSignaled = true
	}
	pendingMu.Unlock()

	if signal {
		signalMain()
	}

	return nil
}

func signalMain() {
	pendingMu.Lock()
	src, rl := mainSource, mainRunLoop
	pendingMu.Unlock()

	if src == 0 || rl == 0 {
		return
	}

	cfRunLoopSourceSignal(src)
	cfRunLoopWakeUp(rl)
}

// Main schedules fn to run on the AppKit main thread. It is safe to call from
// any goroutine, including the main thread itself (fn then runs on the next
// run-loop turn). Queued closures drain in kCFRunLoopCommonModes, including
// menu-tracking and modal-panel run-loop modes.
func Main(fn func()) {
	if fn == nil {
		return
	}

	var (
		warnFull bool
		warnHigh bool
		qlen     int
		lim      int
		schedule bool
	)

	pendingMu.Lock()
	lim = maxPending

	if len(pending) >= lim {
		pendingDropped++

		if !pendingDropWarned {
			pendingDropWarned = true
			warnFull = true
			qlen = len(pending)
		}

		pendingMu.Unlock()

		if warnFull {
			_, _ = fmt.Fprintf(dispatchWarnOut, "bqui: objc: main dispatch queue full (len=%d limit=%d), dropping closure\n", qlen, lim)
		}

		return
	}

	pending = append(pending, fn)
	if mainSource != 0 && mainRunLoop != 0 && !pendingSignaled {
		schedule = true
		pendingSignaled = true
	}

	if !pendingWarned && len(pending) >= warnPending {
		pendingWarned = true
		warnHigh = true
		qlen = len(pending)
	}

	pendingMu.Unlock()

	if warnHigh {
		_, _ = fmt.Fprintf(dispatchWarnOut, "bqui: objc: main dispatch queue backlog (len=%d limit=%d)\n", qlen, lim)
	}

	if schedule {
		signalMain()
	}
}

// drainMain runs the closures queued before it began, in FIFO order and each
// in its own autorelease pool, until they are done or drainBudget has passed;
// the rest, and closures queued meanwhile, wait for the next pass. Closures
// stay in the shared queue until they start, and the source is signaled while
// more wait, so when one enters a nested run loop (a menu's tracking loop, a
// modal panel), that loop's own pass runs the closures queued behind it,
// before those queued later.
func drainMain(_ uintptr) {
	pendingMu.Lock()
	pendingSignaled = false
	dropped := pendingDropped
	pendingDropped = 0
	pendingWarned = false
	pendingDropWarned = false
	deadline := time.Now().Add(drainBudget)
	end := pendingPopped + uint64(len(pending))
	lim := maxPending
	fn, signal := popMainLocked(end, time.Time{})
	pendingMu.Unlock()

	if dropped > 0 {
		_, _ = fmt.Fprintf(dispatchWarnOut, "bqui: objc: main dispatch queue dropped %d closures while full (limit=%d)\n", dropped, lim)
	}

	for fn != nil {
		if signal {
			signalMain()
		}

		WithPool(fn)

		pendingMu.Lock()
		fn, signal = popMainLocked(end, deadline)
		pendingMu.Unlock()
	}

	if signal {
		signalMain()
	}
}

// popMainLocked removes the next closure from the queue. It returns nil when
// the queue is empty, when the pass has run every closure queued before it
// (pendingPopped reached end), or when deadline (zero for none) has passed.
// signal reports that the caller must signal mainSource because closures
// remain: once per pass, unless a nested pass consumed the signal.
// pendingMu must be held.
func popMainLocked(end uint64, deadline time.Time) (fn func(), signal bool) {
	if len(pending) == 0 {
		return nil, false
	}

	if pendingPopped < end && (deadline.IsZero() || time.Now().Before(deadline)) {
		fn = pending[0]
		pending[0] = nil
		pending = pending[1:]
		pendingPopped++

		if len(pending) == 0 {
			pending = nil

			return fn, false
		}
	}

	if mainSource != 0 && mainRunLoop != 0 && !pendingSignaled {
		signal = true
		pendingSignaled = true
	}

	return fn, signal
}
