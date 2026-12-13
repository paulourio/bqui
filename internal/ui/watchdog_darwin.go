//go:build darwin

package ui

import (
	"log/slog"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

const (
	stallPing      = 500 * time.Millisecond
	stallThreshold = time.Second
	maxStallDumps  = 5
	stackDumpBytes = 1 << 20
)

// stalls counts main-thread stalls longer than stallThreshold (smoke).
var stalls atomic.Int64

// Stalls reports how many main-thread stalls the watchdog saw.
func Stalls() int64 { return stalls.Load() }

// WatchStalls pings the main thread and, when a ping waits longer than a
// second, logs every goroutine's stack (the main thread's shows what
// blocked it). At most a few dumps per launch. onStall, when not nil,
// runs first on each dump (from the watchdog's goroutine, so it must
// not block): verbose mode starts a native sample there, which shows
// what the main thread waits on inside AppKit.
func WatchStalls(log *slog.Logger, onStall func()) {
	go func() {
		w := stallWatch{log: log, onStall: onStall, dispatch: objc.OfferMain} // app-wide

		for {
			time.Sleep(stallPing)
			w.ping()
		}
	}()
}

// stallWatch is the watchdog goroutine's state.
type stallWatch struct {
	log     *slog.Logger
	onStall func()
	// dispatch queues fn on the main thread without waiting and reports
	// whether it did (objc.OfferMain). A refusal is offered again on the
	// next poll, so it must not count as a dropped closure.
	dispatch func(fn func()) bool
	dumps    int
}

// ping queues a closure on the main thread and waits until it runs,
// reporting one stall once the wait passes stallThreshold. When the main
// queue is full, the ping is offered again on each poll, so a full queue
// counts as one stall that starts when the ping was sent.
func (w *stallWatch) ping() {
	var answered atomic.Bool

	answer := func() { answered.Store(true) }
	sent := time.Now()
	queued := w.dispatch(answer)
	dumped := false

	for !answered.Load() {
		time.Sleep(stallPing / 10)

		if !queued {
			queued = w.dispatch(answer)
		}

		if waited := time.Since(sent); waited > stallThreshold && !dumped {
			dumped = true
			w.stalled(waited)
		}
	}

	if dumped {
		w.log.Warn("main thread resumed", "after", time.Since(sent).Round(time.Millisecond))
	}
}

// stalled counts a stall and dumps stacks for the first few.
func (w *stallWatch) stalled(waited time.Duration) {
	stalls.Add(1)

	if w.dumps < maxStallDumps {
		w.dumps++

		reportStall(w.log, waited, w.onStall)
	}
}

// reportStall runs onStall, then logs every goroutine's stack.
func reportStall(log *slog.Logger, waited time.Duration, onStall func()) {
	if onStall != nil {
		onStall()
	}

	buf := make([]byte, stackDumpBytes)
	n := runtime.Stack(buf, true)
	log.Warn("main thread stalled", "waited", waited.Round(time.Millisecond), "stacks", string(buf[:n]))
}
