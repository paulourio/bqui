package app

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

// watchLog records the updates a share's watcher receives.
type watchLog struct {
	mu     sync.Mutex
	states []RunState
}

func (l *watchLog) post(fn func()) { fn() }

func (l *watchLog) onUpdate(r *Run) {
	s := r.Snapshot()

	l.mu.Lock()
	l.states = append(l.states, s.State)
	l.mu.Unlock()
}

func (l *watchLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return len(l.states)
}

func (l *watchLog) last() RunState {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.states) == 0 {
		return -1
	}

	return l.states[len(l.states)-1]
}

// waitClosed waits for the run's asynchronous close to finish.
func waitClosed(t *testing.T, r *Run) {
	t.Helper()

	select {
	case <-r.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not close")
	}
}

func share(t *testing.T, r *Run, l *watchLog) func() {
	t.Helper()

	var post func(func())

	var fn func(*Run)

	if l != nil {
		post, fn = l.post, l.onUpdate
	} else {
		post = func(f func()) { f() }
	}

	release, err := r.Share(post, fn)
	if err != nil {
		t.Fatalf("Share: %v", err)
	}

	return release
}

// TestShareKeepsResultsAfterCreatorRelease checks a share keeps the
// results readable and loading after the creator releases, and that the
// share's release then closes the run.
func TestShareKeepsResultsAfterCreatorRelease(t *testing.T) {
	dir := t.TempDir()
	r := heldRun(t, &FakeBackend{}, dir)
	release := share(t, r, nil)

	r.Release()

	// The close, if any, runs on its own goroutine: give it time.
	select {
	case <-r.closed:
		t.Fatal("the run closed while a share holds it")
	case <-time.After(200 * time.Millisecond):
	}

	if files := spillFiles(t, dir); len(files) != 1 {
		t.Fatalf("spill files after the creator released = %v", files)
	}

	rel, err := r.Hold()
	if err != nil {
		t.Fatalf("Hold while shared: %v", err)
	}

	rel()

	g := r.Snapshot().Grid
	before, _, _ := g.Size()

	r.FetchMore(DefaultFetchWindow)
	waitFor(t, func() bool { rows, _, _ := g.Size(); return rows > before })

	release()
	waitClosed(t, r)

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files after the last release = %v", files)
	}

	if _, err := r.Hold(); !errors.Is(err, ErrResultsClosed) {
		t.Errorf("Hold after the last release = %v, want ErrResultsClosed", err)
	}
}

// TestReleaseWithoutShareCloses is the control: the creator alone
// releases and the run closes as Close did.
func TestReleaseWithoutShareCloses(t *testing.T) {
	dir := t.TempDir()
	r := heldRun(t, &FakeBackend{}, dir)

	r.Release()
	waitClosed(t, r)

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files after Release = %v", files)
	}

	if _, err := r.Hold(); !errors.Is(err, ErrResultsClosed) {
		t.Errorf("Hold after Release = %v, want ErrResultsClosed", err)
	}

	if n := r.Owners(); n != 0 {
		t.Errorf("Owners = %d, want 0", n)
	}
}

// TestShareOnce checks a run takes one share at a time.
func TestShareOnce(t *testing.T) {
	r := heldRun(t, &FakeBackend{}, t.TempDir())
	defer r.Close()

	release := share(t, r, nil)

	if n := r.Owners(); n != 2 {
		t.Fatalf("Owners after a share = %d, want 2", n)
	}

	if _, err := r.Share(func(f func()) { f() }, nil); !errors.Is(err, ErrAlreadyShared) {
		t.Fatalf("second Share = %v, want ErrAlreadyShared", err)
	}

	if n := r.Owners(); n != 2 {
		t.Errorf("Owners after a refused share = %d, want 2", n)
	}

	release()

	again := share(t, r, nil)
	again()

	if n := r.Owners(); n != 1 {
		t.Errorf("Owners after both shares released = %d, want 1", n)
	}
}

// TestShareAfterLastRelease checks no share is taken once every owner
// has released.
func TestShareAfterLastRelease(t *testing.T) {
	r := heldRun(t, &FakeBackend{}, t.TempDir())

	r.Release()

	if _, err := r.Share(func(f func()) { f() }, nil); !errors.Is(err, ErrResultsClosed) {
		t.Errorf("Share after the last release = %v, want ErrResultsClosed", err)
	}

	waitClosed(t, r)
}

// TestShareReleaseIdempotent checks repeated releases drop one owner
// each at most.
func TestShareReleaseIdempotent(t *testing.T) {
	dir := t.TempDir()
	r := heldRun(t, &FakeBackend{}, dir)
	defer r.Close()

	first := share(t, r, nil)
	first()
	first()

	second := share(t, r, nil)

	r.Release()
	r.Release()

	if n := r.Owners(); n != 1 {
		t.Fatalf("Owners = %d, want 1 (the second share)", n)
	}

	if files := spillFiles(t, dir); len(files) != 1 {
		t.Errorf("spill files while the second share holds = %v", files)
	}

	second()
	waitClosed(t, r)
}

// TestShareWatchers checks a share's watcher sees updates up to the
// final one, and none after its release; a nil watcher gets nothing.
func TestShareWatchers(t *testing.T) {
	hold := make(chan struct{})
	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{QueryHold: hold}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25000"})
	defer r.Close()

	var l watchLog

	release := share(t, r, &l)

	close(hold)
	wait(t, r)
	waitFor(t, func() bool { s := r.Snapshot(); return s.More && !s.LoadingMore })
	waitFor(t, func() bool { return l.last() == RunDone })

	release()

	n := l.count()
	other := share(t, r, nil) // a share with no watcher
	defer other()

	g := r.Snapshot().Grid
	before, _, _ := g.Size()

	r.FetchMore(DefaultFetchWindow)
	waitFor(t, func() bool { rows, _, _ := g.Size(); s := r.Snapshot(); return rows > before && !s.LoadingMore })

	if got := l.count(); got != n {
		t.Errorf("updates after release = %d, want 0", got-n)
	}
}

// TestShareSurvivesCreatorPostClosed checks a share keeps receiving
// updates when the creator's window has closed (its Post drops work).
func TestShareSurvivesCreatorPostClosed(t *testing.T) {
	hold := make(chan struct{})
	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{QueryHold: hold}, Post: func(func()) {}, SpillDir: t.TempDir(),
		OnUpdate: func(*Run) { t.Error("the closed creator got an update") },
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 20"})

	var l watchLog

	release := share(t, r, &l)

	r.Release()
	close(hold)
	wait(t, r)
	waitFor(t, func() bool { return l.last() == RunDone })

	release()
	waitClosed(t, r)
}

// TestCancelReachesShares checks Cancel from the creator reaches the
// share's watcher.
func TestCancelReachesShares(t *testing.T) {
	hold := make(chan struct{})
	defer close(hold)

	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{QueryHold: hold}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 20"})
	defer r.Close()

	var l watchLog

	release := share(t, r, &l)
	defer release()

	r.Cancel()
	wait(t, r)
	waitFor(t, func() bool { return l.last() == RunCancelled })
}

// TestReleaseDoesNotBlock checks the last release returns while the
// fetcher is still busy, and the close finishes once it drains.
func TestReleaseDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	be := &blockingPages{FakeBackend: &FakeBackend{}, entered: make(chan struct{}), open: make(chan struct{})}
	r := heldRun(t, be, dir)

	r.FetchMore(DefaultFetchWindow)

	select {
	case <-be.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the fetcher did not ask for the next page")
	}

	start := time.Now()

	r.Release()

	if d := time.Since(start); d > 100*time.Millisecond {
		t.Errorf("Release took %v", d)
	}

	select {
	case <-r.closed:
		t.Fatal("closed before the fetcher drained")
	default:
	}

	close(be.open)
	waitClosed(t, r)

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files after the close = %v", files)
	}
}

// TestLastReleaseWaitsForHold checks an open hold keeps the spill file
// past the last owner's release.
func TestLastReleaseWaitsForHold(t *testing.T) {
	dir := t.TempDir()
	r := heldRun(t, &FakeBackend{}, dir)

	rel, err := r.Hold()
	if err != nil {
		t.Fatal(err)
	}

	release := share(t, r, nil)

	r.Release()
	release()
	waitClosed(t, r)

	if files := spillFiles(t, dir); len(files) != 1 {
		t.Fatalf("spill files while held = %v", files)
	}

	rel()

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files after the hold ended = %v", files)
	}
}

// TestOwnersStorm races the creator's Release, share/release
// cycles, holds and FetchMore; the run must close exactly once, free its
// spill file, and refuse holds and shares afterwards.
func TestOwnersStorm(t *testing.T) {
	for round := range 20 {
		dir := t.TempDir()
		r := heldRun(t, &FakeBackend{}, dir)

		var wg sync.WaitGroup

		stop := make(chan struct{})

		var shares, refused atomic.Int64

		for range 4 {
			wg.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}

					rel, err := r.Share(func(fn func()) { go fn() }, func(*Run) {})
					switch {
					case err == nil:
						shares.Add(1)
						if h, herr := r.Hold(); herr == nil {
							r.FetchMore(DefaultFetchWindow)
							h()
						}
						rel()
						rel()
					case errors.Is(err, ErrAlreadyShared):
						refused.Add(1)
					case errors.Is(err, ErrResultsClosed):
						return
					default:
						t.Errorf("Share: %v", err)
						return
					}
				}
			})
		}

		time.Sleep(20 * time.Millisecond)
		r.Release()
		r.Release()

		// Keep sharing until it closes (a share may keep it alive briefly).
		select {
		case <-r.closed:
		case <-time.After(10 * time.Second):
			close(stop)
			wg.Wait()
			t.Fatalf("round %d: never closed; owners %d", round, r.Owners())
		}

		close(stop)
		wg.Wait()

		if n := r.Owners(); n != 0 {
			t.Fatalf("round %d: owners %d after close", round, n)
		}

		if _, err := r.Hold(); !errors.Is(err, ErrResultsClosed) {
			t.Fatalf("round %d: Hold after close: %v", round, err)
		}

		if _, err := r.Share(nil, nil); !errors.Is(err, ErrResultsClosed) {
			t.Fatalf("round %d: Share after close: %v", round, err)
		}

		if files := spillFiles(t, dir); len(files) != 0 {
			t.Fatalf("round %d: spill files left %v", round, files)
		}
	}
}

// TestReleaseInsideWatcher releases the share from its own update
// callback (a window closing on an update): no deadlock, the run closes
// once the creator has released.
func TestReleaseInsideWatcher(t *testing.T) {
	dir := t.TempDir()
	r := heldRun(t, &FakeBackend{}, dir)

	var rel func()

	var once sync.Once

	got := make(chan struct{})

	rel, err := r.Share(func(fn func()) { fn() }, func(*Run) {
		once.Do(func() { rel(); close(got) })
	})
	if err != nil {
		t.Fatal(err)
	}

	r.Release()
	r.FetchMore(DefaultFetchWindow) // an update reaches the watcher

	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher never ran")
	}

	waitClosed(t, r)
}

// TestCloseWhileShared: Close (the discard-now primitive) while a share is
// held; the share's later release must not reopen or double free.
func TestCloseWhileShared(t *testing.T) {
	dir := t.TempDir()
	r := heldRun(t, &FakeBackend{}, dir)

	rel := share(t, r, nil)
	r.Close()

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Fatalf("spill files %v", files)
	}

	rel()
	r.Release()

	if n := r.Owners(); n != 0 {
		t.Errorf("owners %d", n)
	}
}
