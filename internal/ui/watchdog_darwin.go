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
		w := stallWatch{log: log, onStall: onStall}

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
	dumps   int
}

// ping queues a closure on the main thread and waits until it runs,
// reporting a stall once the wait passes stallThreshold.
func (w *stallWatch) ping() {
	var answered atomic.Bool

	sent := time.Now()
	if !objc.MainQueued(func() { answered.Store(true) }) { // app-wide
		// The main thread started nothing for objc's stall limit.
		w.stalled(time.Since(sent))

		return
	}

	dumped := false

	for !answered.Load() {
		time.Sleep(stallPing / 10)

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
