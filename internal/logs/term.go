package logs

import (
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// queueLines bounds the records waiting for the terminal.
const queueLines = 256

// queuedWriter hands writes to a goroutine, so a terminal that stops
// reading (a paused pager, a stopped tty, a full pipe) never blocks the
// goroutine that logs, the main thread included. Past queueLines waiting
// records it drops them and later writes how many it dropped.
type queuedWriter struct {
	out     io.Writer
	queue   chan []byte
	dropped atomic.Int64
	done    chan struct{}

	mu     sync.RWMutex // Close against in-flight Writes
	closed bool
}

func newQueuedWriter(out io.Writer, size int) *queuedWriter {
	w := &queuedWriter{out: out, queue: make(chan []byte, size), done: make(chan struct{})}

	go w.run()

	return w
}

// Write queues a copy of p. It never blocks and never fails.
func (w *queuedWriter) Write(p []byte) (int, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if w.closed {
		return len(p), nil
	}

	select {
	case w.queue <- append([]byte(nil), p...):
	default:
		w.dropped.Add(1)
	}

	return len(p), nil
}

func (w *queuedWriter) run() {
	defer close(w.done)

	for p := range w.queue {
		if n := w.dropped.Swap(0); n > 0 {
			_, _ = fmt.Fprintf(w.out, "bqui: %d log records not shown here: the terminal was not reading (see bqui.log)\n", n)
		}

		_, _ = w.out.Write(p)
	}
}

// Close stops taking writes and waits up to wait for the queue to drain.
func (w *queuedWriter) Close(wait time.Duration) {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()

	select {
	case <-w.done:
	case <-time.After(wait):
	}
}
