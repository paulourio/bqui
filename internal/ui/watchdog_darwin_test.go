//go:build darwin

package ui

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.b.String()
}

// TestStallWatchFullQueueIsOneStall pings a main thread whose queue stays
// full for 1.5 s, so the watchdog's dispatch is refused. The ping must
// report one stall after stallThreshold, not at once, keep the other dumps,
// and log that the main thread resumed. It used to wait in MainQueued for
// objc's 5 s stall limit, then report and return without the resume line.
func TestStallWatchFullQueueIsOneStall(t *testing.T) {
	const full = 1500 * time.Millisecond

	out := &lockedBuffer{}
	start := time.Now()

	var (
		mu      sync.Mutex
		reports []time.Duration
		refused atomic.Int64
	)

	w := stallWatch{
		log: slog.New(slog.NewTextHandler(out, nil)),
		onStall: func() {
			mu.Lock()
			reports = append(reports, time.Since(start))
			mu.Unlock()
		},
		dispatch: func(fn func()) bool {
			if time.Since(start) < full {
				refused.Add(1)

				return false // queue full
			}

			go fn()

			return true
		},
	}

	before := stalls.Load()
	w.ping()

	mu.Lock()
	got := append([]time.Duration(nil), reports...)
	mu.Unlock()

	if len(got) != 1 {
		t.Fatalf("reports = %v, want one for one stall", got)
	}

	if got[0] < stallThreshold || got[0] >= full {
		t.Fatalf("stall reported after %v, want between %v and %v", got[0], stallThreshold, full)
	}

	if n := stalls.Load() - before; n != 1 || w.dumps != 1 {
		t.Fatalf("stalls +%d, dumps %d; want 1 and 1", n, w.dumps)
	}

	// The ping was re-offered on each poll (about 30 times in 1.5 s), and
	// all those refusals made one stall. WatchStalls offers through
	// objc.OfferMain, whose refusals are not counted as dropped closures
	// (objc's TestOfferMainRefusalIsNotADrop).
	if n := refused.Load(); n < 10 {
		t.Fatalf("dispatch refused %d times, want the ping re-offered on each poll", n)
	}

	if !strings.Contains(out.String(), "main thread resumed") {
		t.Fatal(`no "main thread resumed" line after the stall`)
	}

	// Control: a responsive main thread reports nothing.
	w.dispatch = func(fn func()) bool { go fn(); return true }
	w.ping()

	if n := stalls.Load() - before; n != 1 || w.dumps != 1 {
		t.Fatalf("control: stalls +%d, dumps %d after a prompt ping; want 1 and 1", n, w.dumps)
	}
}
