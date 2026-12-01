package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// heldRun starts a paged REST run with its spill file in dir and waits
// for the first window.
func heldRun(t *testing.T, be QueryBackend, dir string) *Run {
	t.Helper()

	rn := NewRunner(RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: dir})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 25000"})
	if s := wait(t, r); s.State != RunDone || s.Source != "rest" {
		t.Fatalf("snapshot = %+v", s)
	}

	waitFor(t, func() bool { s := r.Snapshot(); return s.More && !s.LoadingMore })

	if files := spillFiles(t, dir); len(files) != 1 {
		t.Fatalf("spill files = %v", files)
	}

	return r
}

// TestHoldReadsAfterClose checks a held run stays readable, its chunk
// cache still caching, after Close, and that the last release frees it.
func TestHoldReadsAfterClose(t *testing.T) {
	dir := t.TempDir()
	r := heldRun(t, &FakeBackend{}, dir)
	g := r.Snapshot().Grid

	release, err := r.Hold()
	if err != nil {
		t.Fatal(err)
	}

	r.Close()

	if files := spillFiles(t, dir); len(files) != 1 {
		t.Fatalf("spill files while held = %v", files)
	}

	rows, _, _ := g.Size()
	for i := range rows {
		if _, err := g.Row(i); err != nil {
			t.Fatalf("row %d after Close: %v", i, err)
		}
	}

	if st := g.CacheStats(); st.ChunkEntries == 0 {
		t.Errorf("held grid does not cache chunks: %+v", st)
	}

	release()
	release() // idempotent

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files after the last release = %v", files)
	}

	if st := g.CacheStats(); st.ChunkEntries != 0 || st.RowEntries != 0 || st.ChunkBytes != 0 || st.RowBytes != 0 {
		t.Errorf("cache after the last release = %+v", st)
	}

	if _, err := r.Hold(); !errors.Is(err, ErrResultsClosed) {
		t.Errorf("Hold after Close = %v, want ErrResultsClosed", err)
	}
}

// TestHoldCap checks maxHolds holds succeed and the next one is refused,
// and that a release makes room again.
func TestHoldCap(t *testing.T) {
	r := heldRun(t, &FakeBackend{}, t.TempDir())
	defer r.Close()

	releases := make([]func(), 0, maxHolds)

	for i := range maxHolds {
		rel, err := r.Hold()
		if err != nil {
			t.Fatalf("hold %d: %v", i+1, err)
		}

		releases = append(releases, rel)
	}

	if _, err := r.Hold(); !errors.Is(err, ErrTooManyHolds) {
		t.Fatalf("hold %d = %v, want ErrTooManyHolds", maxHolds+1, err)
	}

	releases[0]()
	releases[0]() // a second release must not free another slot

	rel, err := r.Hold()
	if err != nil {
		t.Fatalf("hold after a release: %v", err)
	}

	if _, err := r.Hold(); !errors.Is(err, ErrTooManyHolds) {
		t.Errorf("hold over the cap after a double release = %v, want ErrTooManyHolds", err)
	}

	rel()

	for _, rel := range releases[1:] {
		rel()
	}
}

// blockingPages blocks result pages past the first window, ignoring
// cancellation, until open is closed: a fetcher that is slow to drain.
// Both page reads block, since the fetcher may use either.
type blockingPages struct {
	*FakeBackend

	entered chan struct{}
	open    chan struct{}
	once    sync.Once
}

func (b *blockingPages) block(token string) {
	var start, total int
	if _, err := fmt.Sscanf(token, "%d/%d", &start, &total); err == nil && start >= DefaultFetchWindow {
		b.once.Do(func() { close(b.entered) })
		<-b.open
	}
}

func (b *blockingPages) ResultPage(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bigquery.GetQueryResultsResponse, error) {
	b.block(token)

	return b.FakeBackend.ResultPage(ctx, job, token, maxRows)
}

func (b *blockingPages) ResultPageRaw(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bq.RawPage, error) {
	b.block(token)

	return b.FakeBackend.ResultPageRaw(ctx, job, token, maxRows)
}

// TestHoldReleaseDuringDrain checks a release while Close still waits for
// the fetcher leaves the spill file alone, and Close frees it afterwards.
func TestHoldReleaseDuringDrain(t *testing.T) {
	dir := t.TempDir()
	be := &blockingPages{FakeBackend: &FakeBackend{}, entered: make(chan struct{}), open: make(chan struct{})}
	r := heldRun(t, be, dir)

	release, err := r.Hold()
	if err != nil {
		t.Fatal(err)
	}

	r.FetchMore(DefaultFetchWindow)

	select {
	case <-be.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the fetcher did not ask for the next page")
	}

	closed := make(chan struct{})

	go func() {
		r.Close()
		close(closed)
	}()

	// Wait until Close has begun (Hold refused); a hold taken before that
	// is given back at once.
	waitFor(t, func() bool {
		rel, err := r.Hold()
		if err == nil {
			rel()
		}

		return errors.Is(err, ErrResultsClosed)
	})
	release()

	if files := spillFiles(t, dir); len(files) != 1 {
		t.Fatalf("spill files after a release during the drain = %v", files)
	}

	select {
	case <-closed:
		t.Fatal("Close returned before the fetcher drained")
	default:
	}

	close(be.open)

	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return")
	}

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files after Close = %v", files)
	}
}

// TestHoldStress races Hold, release and Close on 100 runs, 10 at a
// time; run it with -race. No spill file is left.
func TestHoldStress(t *testing.T) {
	const batch = 10

	runs := 100
	if testing.Short() {
		runs = batch
	}

	dir := t.TempDir()
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: dir})

	var all sync.WaitGroup

	for i := range runs {
		if i%batch == 0 {
			all.Wait()
		}

		all.Go(func() {
			r := rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 2000"})
			<-r.Done()

			var wg sync.WaitGroup

			for range 4 {
				wg.Go(func() {
					for range 4 {
						rel, err := r.Hold()
						if err != nil {
							if !errors.Is(err, ErrResultsClosed) && !errors.Is(err, ErrTooManyHolds) {
								t.Errorf("Hold: %v", err)
							}

							continue
						}

						if g := r.Snapshot().Grid; g != nil {
							if _, err := g.Row(0); err != nil {
								t.Errorf("held row: %v", err)
							}
						}

						rel()
						rel()
					}
				})
			}

			wg.Go(r.Close)
			wg.Wait()
		})
	}

	all.Wait()

	if files := spillFiles(t, dir); len(files) != 0 {
		t.Errorf("spill files = %v", files)
	}
}
