package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/editor"
)

// loaderRig drives a DocTablesLoader with a fake clock and a UI queue the
// test drains, so every loader method runs on the test goroutine.
type loaderRig struct {
	t      *testing.T
	l      *DocTablesLoader
	ui     chan func()
	timers []*fakeTimer

	mu      sync.Mutex
	fetches []string               // URIs asked for, in order
	block   chan struct{}          // when set, fetches wait for it (or ctx)
	reply   func(uri string) error // nil: success
	ctxs    []context.Context      // each fetch's context
	result  lsp.DocumentTablesResult
	changes int
}

type fakeTimer struct {
	fn      func()
	stopped bool
}

func newLoaderRig(t *testing.T) *loaderRig {
	t.Helper()

	r := &loaderRig{t: t, ui: make(chan func(), 64)}
	r.result = lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{{Ref: "p.d.t", Role: "read"}}}

	fetch := func(ctx context.Context, uri string) (DocTablesReply, error) {
		r.mu.Lock()
		r.fetches = append(r.fetches, uri)
		r.ctxs = append(r.ctxs, ctx)
		block, reply, res := r.block, r.reply, r.result
		r.mu.Unlock()

		if block != nil {
			select {
			case <-block:
			case <-ctx.Done():
				return DocTablesReply{}, ctx.Err()
			}
		}

		if reply != nil {
			if err := reply(uri); err != nil {
				return DocTablesReply{}, err
			}
		}

		return DocTablesReply{Tables: res}, nil
	}

	after := func(_ time.Duration, fn func()) func() {
		ft := &fakeTimer{fn: fn}
		r.timers = append(r.timers, ft)

		return func() { ft.stopped = true }
	}

	r.l = NewDocTablesLoader(fetch, func(fn func()) { r.ui <- fn }, func() { r.changes++ }, DocTablesLoaderOptions{After: after})

	return r
}

// tick fires the live timers (the debounce elapsing) and runs the UI work
// they post, and only that: fetch replies wait for settle. A fetch it
// starts has reached the fake backend when tick returns.
func (r *loaderRig) tick() {
	r.t.Helper()

	timers := r.timers
	r.timers = nil
	before, wasInFlight := r.fetchCount(), r.l.inFlight

	for _, ft := range timers {
		if !ft.stopped {
			ft.stopped = true
			ft.fn()
			(<-r.ui)()
		}
	}

	if !r.l.inFlight || wasInFlight {
		return
	}

	deadline := time.Now().Add(5 * time.Second)
	for r.fetchCount() == before {
		if time.Now().After(deadline) {
			r.t.Fatal("started fetch never ran")
		}

		time.Sleep(time.Millisecond)
	}
}

// settle waits for one fetch reply to land and runs it.
func (r *loaderRig) settle() {
	r.t.Helper()

	select {
	case fn := <-r.ui:
		fn()
	case <-time.After(5 * time.Second):
		r.t.Fatal("no reply posted")
	}
}

func (r *loaderRig) fetchCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.fetches)
}

const (
	pathA = "/Users/Me/Library/wb/A.sql"
	uriA  = "file:///users/me/library/wb/a.sql"
	pathB = "/Users/Me/Library/wb/B.sql"
	uriB  = "file:///users/me/library/wb/b.sql"
)

func TestDocTablesLoaderDebounce(t *testing.T) {
	r := newLoaderRig(t)
	r.l.SetDocument(pathA)

	if r.l.Status() != DocTablesWaiting {
		t.Fatalf("status = %v", r.l.Status())
	}

	for range 10 {
		r.l.Analyzed(uriA)
	}

	// Each trigger restarts the one timer: only the newest is live, so the
	// fetch waits for the last trigger, not the first.
	live := 0
	for _, ft := range r.timers {
		if !ft.stopped {
			live++
		}
	}

	if len(r.timers) != 10 || live != 1 || r.timers[len(r.timers)-1].stopped {
		t.Fatalf("%d timers, %d live, newest stopped %v", len(r.timers), live, r.timers[len(r.timers)-1].stopped)
	}

	r.tick()
	r.settle()

	if n := r.fetchCount(); n != 1 {
		t.Fatalf("%d fetches for 10 triggers in one debounce", n)
	}

	if r.l.Status() != DocTablesReady || len(r.l.Result().Tables.Tables) != 1 {
		t.Fatalf("status %v, result %+v", r.l.Status(), r.l.Result())
	}
}

func TestDocTablesLoaderSingleFlight(t *testing.T) {
	r := newLoaderRig(t)
	r.block = make(chan struct{})
	r.l.SetDocument(pathA)
	r.l.Analyzed(uriA)
	r.tick()

	// Three triggers while the request runs ask for one follow-up.
	r.l.Analyzed(uriA)
	r.l.Analyzed(uriA)
	r.l.Refresh()
	r.tick()

	if n := r.fetchCount(); n != 1 {
		t.Fatalf("%d fetches while one is in flight", n)
	}

	r.mu.Lock()
	close(r.block)
	r.block = nil
	r.mu.Unlock()

	r.settle()
	r.tick()
	r.settle()
	r.tick()

	if n := r.fetchCount(); n != 2 {
		t.Fatalf("%d fetches, want 2 (one follow-up)", n)
	}
}

func TestDocTablesLoaderSwitchCancels(t *testing.T) {
	r := newLoaderRig(t)
	r.block = make(chan struct{})
	r.l.SetDocument(pathA)
	r.l.Analyzed(uriA)
	r.tick()

	r.l.SetDocument(pathB)

	r.mu.Lock()
	ctxA := r.ctxs[0]
	r.mu.Unlock()

	select {
	case <-ctxA.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("A's request not cancelled")
	}

	r.settle() // A's late reply lands and is dropped

	if r.l.Status() != DocTablesWaiting || len(r.l.Result().Tables.Tables) != 0 || r.l.Err() != nil {
		t.Fatalf("after switch: %v %+v %v", r.l.Status(), r.l.Result(), r.l.Err())
	}

	// A URI for another path is ignored (negative control).
	r.l.Analyzed(uriA)
	r.tick()

	if n := r.fetchCount(); n != 1 {
		t.Fatalf("%d fetches; A's diagnostics fetched for B", n)
	}

	r.mu.Lock()
	r.block = nil
	r.mu.Unlock()

	r.l.Analyzed(uriB)
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesReady || r.fetches[1] != uriB {
		t.Fatalf("B: %v, fetches %q", r.l.Status(), r.fetches)
	}
}

func TestDocTablesLoaderSamePath(t *testing.T) {
	r := newLoaderRig(t)
	r.l.SetDocument(pathA)
	r.l.Analyzed(uriA)
	r.tick()
	r.settle()

	changes := r.changes
	r.l.SetDocument(pathA)
	r.tick()

	if r.l.Status() != DocTablesReady || r.fetchCount() != 1 || r.changes != changes {
		t.Fatalf("same path reset the loader: %v, %d fetches", r.l.Status(), r.fetchCount())
	}
}

func TestDocTablesLoaderErrors(t *testing.T) {
	r := newLoaderRig(t)
	r.reply = func(string) error { return fmt.Errorf("%w: unknown", editor.ErrNotOpen) }
	r.l.SetDocument(pathA)
	r.l.Analyzed(uriA)
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesWaiting || r.l.Err() != nil {
		t.Fatalf("not open: %v %v", r.l.Status(), r.l.Err())
	}

	boom := errors.New("boom")
	r.reply = func(string) error { return boom }
	r.l.Analyzed(uriA)
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesFailed || !errors.Is(r.l.Err(), boom) {
		t.Fatalf("failure: %v %v", r.l.Status(), r.l.Err())
	}

	// The next analysis recovers.
	r.reply = nil
	r.l.Analyzed(uriA)
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesReady || r.l.Err() != nil {
		t.Fatalf("recovery: %v %v", r.l.Status(), r.l.Err())
	}
}

func TestDocTablesLoaderTimeout(t *testing.T) {
	r := newLoaderRig(t)
	r.block = make(chan struct{})
	r.l.opts.Timeout = 10 * time.Millisecond
	r.l.SetDocument(pathA)
	r.l.Analyzed(uriA)
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesFailed || !errors.Is(r.l.Err(), errDocTablesTimeout) {
		t.Fatalf("timeout: %v %v", r.l.Status(), r.l.Err())
	}
}

func TestDocTablesLoaderURIMemory(t *testing.T) {
	r := newLoaderRig(t)

	// A reused model: its URI is known, so no diagnostics are needed.
	r.l.Analyzed(uriB)
	r.l.SetDocument(pathB)
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesReady {
		t.Fatalf("reused model: %v", r.l.Status())
	}

	// 32 more URIs push B out (the oldest), so B waits again.
	for i := range maxDocTableURIs {
		r.l.Analyzed(fmt.Sprintf("file:///other/%d.sql", i))
	}

	if len(r.l.uris) != maxDocTableURIs {
		t.Fatalf("%d URIs remembered", len(r.l.uris))
	}

	r.l.SetDocument(pathA)
	r.l.SetDocument(pathB)
	r.tick()

	if r.l.Status() != DocTablesWaiting || r.fetchCount() != 1 {
		t.Fatalf("evicted URI still used: %v, %d fetches", r.l.Status(), r.fetchCount())
	}

	// Control: 31 newer URIs keep the 32nd-newest.
	r.l.Analyzed(uriA)

	for i := range maxDocTableURIs - 1 {
		r.l.Analyzed(fmt.Sprintf("file:///more/%d.sql", i))
	}

	r.l.SetDocument(pathA)
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesReady {
		t.Fatalf("kept URI not used: %v", r.l.Status())
	}
}

func TestDocTablesLoaderDefaultModel(t *testing.T) {
	r := newLoaderRig(t)
	r.l.SetDocument("")
	r.l.Analyzed("bqui-object:/p.d.t") // not a document
	r.tick()

	if r.fetchCount() != 0 {
		t.Fatal("fetched for a non-file URI")
	}

	r.l.Analyzed("file:///bqui/tab-1.sql")
	r.tick()
	r.settle()

	if r.l.Status() != DocTablesReady {
		t.Fatalf("default model: %v", r.l.Status())
	}
}

func TestDocTablesLoaderClose(t *testing.T) {
	r := newLoaderRig(t)
	r.block = make(chan struct{})
	r.l.SetDocument(pathA)
	r.l.Analyzed(uriA)
	r.tick()

	r.l.Close()
	changes := r.changes

	r.settle() // the cancelled reply
	r.l.Analyzed(uriA)
	r.l.Refresh()
	r.l.SetDocument(pathB)
	r.tick()

	if r.fetchCount() != 1 || r.changes != changes {
		t.Fatalf("after Close: %d fetches, %d changes", r.fetchCount(), r.changes-changes)
	}
}

// TestDocTablesLoaderVisibility verifies P3-03: while hidden, Analyzed and
// Refresh mark the loader stale without issuing bqpls RPCs, and becoming
// visible triggers a single debounced refresh (and none when not stale).
func TestDocTablesLoaderVisibility(t *testing.T) {
	r := newLoaderRig(t)
	r.l.SetVisible(false)
	r.l.SetDocument(pathA)

	for range 5 {
		r.l.Analyzed(uriA)
	}
	r.l.Refresh()
	r.tick()

	if n := r.fetchCount(); n != 0 {
		t.Fatalf("fetched %d times while hidden, want 0", n)
	}

	// Becoming visible schedules one debounced fetch.
	r.l.SetVisible(true)
	r.tick()
	r.settle()

	if n := r.fetchCount(); n != 1 || r.l.Status() != DocTablesReady {
		t.Fatalf("after reveal: fetches=%d status=%v, want 1 Ready", n, r.l.Status())
	}

	// Hiding and revealing without changes performs no redundant fetch.
	r.l.SetVisible(false)
	r.l.SetVisible(true)
	r.tick()

	if n := r.fetchCount(); n != 1 {
		t.Fatalf("redundant fetch on unchanged reveal: %d", n)
	}

	// Hiding while a debounce timer is armed suppresses the pending fetch
	// until revealed again.
	r.l.Analyzed(uriA)
	r.l.SetVisible(false)
	r.tick()

	if n := r.fetchCount(); n != 1 {
		t.Fatalf("armed timer fired after hide: %d fetches", n)
	}

	r.l.SetVisible(true)
	r.tick()
	r.settle()

	if n := r.fetchCount(); n != 2 {
		t.Fatalf("after second reveal: fetches=%d, want 2", n)
	}
}
