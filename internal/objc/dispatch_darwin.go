//go:build darwin

package objc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"structs"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
)

const (
	coreFoundation = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"

	// defaultMaxPending caps the closures queued from background goroutines,
	// so a stalled main thread cannot grow pending without bound. At the cap
	// a background caller waits for room (see MainQueued).
	defaultMaxPending  = 4096
	defaultWarnPending = 1024

	// defaultMainReserve is the room past maxPending open only to callers on
	// the main thread, which never wait: their closures are dropped only
	// when the reserve is full too.
	defaultMainReserve = 1024

	// defaultStallDrop is how long a background caller waits at the cap,
	// with the main thread starting no closure, before its closure is
	// dropped. By then the stall watchdog has reported the stall.
	defaultStallDrop = 5 * time.Second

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

	// pendingSpace, when not nil, is closed by the next pop that leaves the
	// queue under maxPending; background callers waiting at the cap select
	// on it.
	pendingSpace chan struct{}

	maxPending  = defaultMaxPending
	warnPending = defaultWarnPending
	mainReserve = defaultMainReserve
	stallDrop   = defaultStallDrop
	drainBudget = defaultDrainBudget

	// onMainThread reports whether the caller runs on the main thread
	// (pthread_main_np). registerDispatchCF sets it; it is read under
	// pendingMu, only when the queue is at the cap. nil means "not main".
	onMainThread func() bool

	// dispatchWarnOut receives queue backlog and drop warnings (os.Stderr,
	// which internal/logs redirects to bqui.log on fd 2).
	dispatchWarnOut io.Writer = os.Stderr
)

var errRunLoopSource = errors.New("objc: CFRunLoopSourceCreate returned nil")

// sourceSerial numbers the run loop sources initDispatchOn makes (their
// info, which drainMain ignores), so no two compare equal.
var sourceSerial atomic.Uintptr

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

	sys, err := lib(LibSystem)
	if err != nil {
		return err
	}

	var pthreadMainNP func() int32

	purego.RegisterLibFunc(&pthreadMainNP, sys, "pthread_main_np")

	pendingMu.Lock()
	onMainThread = func() bool { return pthreadMainNP() != 0 }
	pendingMu.Unlock()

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

	// CFRunLoop keeps a mode's sources in a set and compares version-0
	// sources by order, callbacks and info. With the same perform and no
	// info, a second source equals the first: CFRunLoopAddSource then
	// skips it (signaling it never runs drainMain), and removing it
	// removes the first. A distinct info keeps each source its own.
	ctx := cfRunLoopSourceContext{
		version: 0,
		info:    sourceSerial.Add(1),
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

// IsMainThread reports whether the caller runs on the process's main
// thread (pthread_main_np), the one whose run loop drains Main. It is
// false before Load.
func IsMainThread() bool {
	pendingMu.Lock()
	f := onMainThread
	pendingMu.Unlock()

	return f != nil && f()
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
// menu-tracking and modal-panel run-loop modes. At the queue's bound it
// behaves as MainQueued, which says when fn is dropped.
func Main(fn func()) { MainQueued(fn) }

// MainQueued is Main that reports whether fn was queued. The queue holds
// maxPending closures (4096). At that bound:
//
//   - A caller on the main thread never waits: it may use mainReserve more
//     slots (1024), and past them fn is dropped.
//   - Any other caller waits until the main thread starts a closure and
//     frees a slot. When it starts none for stallDrop (5 s), fn is dropped.
//
// Every drop is counted. The first drop of a drain pass is logged with the
// limit it hit, and the next drain pass logs how many were dropped. A nil
// fn returns false.
func MainQueued(fn func()) bool { return mainQueue(fn, queueWait) }

// TryMain is MainQueued for a caller that must not wait: off the main
// thread, at the bound it drops fn at once and returns false. Use it where
// the main thread may be waiting for the caller (Close and termination
// paths).
func TryMain(fn func()) bool { return mainQueue(fn, queueTry) }

// OfferMain is TryMain for a caller that offers fn again later, such as
// the stall watchdog's ping: at the bound it returns false at once, on any
// thread, and the refusal is not a drop, so it is neither counted nor
// logged. It never uses the main thread's reserve.
func OfferMain(fn func()) bool { return mainQueue(fn, queueOffer) }

// queueMode says what mainQueue does at the queue's bound.
type queueMode uint8

const (
	queueWait  queueMode = iota // off main, wait for space (MainQueued)
	queueTry                    // off main, drop at once (TryMain)
	queueOffer                  // refuse at once, uncounted (OfferMain)
)

func mainQueue(fn func(), mode queueMode) bool {
	if fn == nil {
		return false
	}

	var (
		warnHigh bool
		qlen     int
		lim      int
		schedule bool
	)

	pendingMu.Lock()
	lim = maxPending

	for len(pending) >= maxPending {
		if mode == queueOffer {
			pendingMu.Unlock()

			return false
		}

		if onMainThread != nil && onMainThread() {
			if len(pending) < maxPending+mainReserve {
				break
			}

			dropMainLocked("bqui: objc: main dispatch queue and its main-thread reserve full (len=%d limit=%d+%d), dropping closure\n",
				len(pending), maxPending, mainReserve)

			return false
		}

		if mode == queueTry {
			dropMainLocked("bqui: objc: main dispatch queue full (len=%d limit=%d), dropping closure that cannot wait\n",
				len(pending), maxPending)

			return false
		}

		if !waitSpaceLocked() {
			dropMainLocked("bqui: objc: main thread started no closure for %s with %d queued (limit=%d), dropping closure\n",
				stallDrop, len(pending), maxPending)

			return false
		}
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

	return true
}

// dropMainLocked counts a dropped closure, unlocks pendingMu and, on the
// first drop of this drain pass, logs format with args.
func dropMainLocked(format string, args ...any) {
	pendingDropped++
	warn := !pendingDropWarned
	pendingDropWarned = true
	pendingMu.Unlock()

	if warn {
		_, _ = fmt.Fprintf(dispatchWarnOut, format, args...)
	}
}

// waitSpaceLocked waits, with pendingMu released, until a pop frees a slot
// or stallDrop passes. It reports false when stallDrop passed and no
// closure started meanwhile; true means the caller checks the queue again,
// since another waiter may have taken the slot. pendingMu must be held; it
// is held again on return.
func waitSpaceLocked() bool {
	if pendingSpace == nil {
		pendingSpace = make(chan struct{})
	}

	space, popped := pendingSpace, pendingPopped
	timer := time.NewTimer(stallDrop)

	pendingMu.Unlock()

	stalled := false

	select {
	case <-space:
	case <-timer.C:
		stalled = true
	}

	timer.Stop()
	pendingMu.Lock()

	return !stalled || pendingPopped != popped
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

		if pendingSpace != nil && len(pending) < maxPending {
			close(pendingSpace)
			pendingSpace = nil
		}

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
