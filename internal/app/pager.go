package app

import (
	"context"
	"sync"
	"sync/atomic"
)

// Fetch windows: results load a window of rows, then more on demand (when
// the grid scrolls near the end), instead of the whole result at once. A
// window also ends after DefaultFetchWindowBytes of fetched data, so rows
// of megabytes pause too (10k rows of 10 MiB would otherwise fetch until
// the spill cap).
const (
	DefaultFetchWindow      = 10_000
	DefaultFetchWindowBytes = 256 << 20
	PreviewWindow           = 1_000
	// DefaultPreviewWindowBytes bounds a preview's window: a few big rows
	// (previews of 10-16 MB rows read the whole 60-98 MB table).
	DefaultPreviewWindowBytes = 32 << 20
)

// pager is a run's on-demand row fetching state.
type pager struct {
	want        atomic.Int64 // rows wanted so far
	wantBytes   atomic.Int64 // fetched bytes wanted so far
	haveBytes   atomic.Int64 // fetched bytes so far (reported by the fetcher)
	windowBytes atomic.Int64
	demand      chan struct{} // wakes a paused fetcher
	wg          sync.WaitGroup
}

func newPager(window, windowBytes int64) *pager {
	p := &pager{demand: make(chan struct{}, 1)}
	p.setWindow(window, windowBytes)

	return p
}

// setWindow configures the first window (rows and bytes) and the byte
// increment of later FetchMore calls. Call before fetching starts.
func (p *pager) setWindow(window, windowBytes int64) {
	p.want.Store(window)
	p.windowBytes.Store(windowBytes)
	p.wantBytes.Store(windowBytes)
}

// raise sets v to at least n.
func raise(v *atomic.Int64, n int64) {
	for {
		cur := v.Load()
		if cur >= n || v.CompareAndSwap(cur, n) {
			return
		}
	}
}

// satisfied reports whether the fetcher, having rows rows and bytes bytes,
// has filled the current window.
func (p *pager) satisfied(rows, bytes int64) bool {
	p.haveBytes.Store(bytes)

	return rows >= p.want.Load() || bytes >= p.wantBytes.Load()
}

// FetchMore asks for n more rows than currently loaded, and another
// window of bytes (no-op when the results are complete or still loading
// the current window).
func (r *Run) FetchMore(n int64) {
	r.mu.Lock()
	more := r.snap.More
	r.mu.Unlock()

	if !more || r.pager == nil {
		return
	}

	rows := int64(0)
	if g := r.Snapshot().Grid; g != nil {
		rows, _, _ = g.Size()
	}

	raise(&r.pager.want, rows+n)
	raise(&r.pager.wantBytes, r.pager.haveBytes.Load()+r.pager.windowBytes.Load())

	select {
	case r.pager.demand <- struct{}{}:
	default:
	}
}

// waitDemand pauses the fetcher, which has rows rows and bytes bytes,
// until another window is wanted. It returns false when the run is
// cancelled or closed. ready (fetchInBackground's) runs once the
// snapshot says more rows remain, so the run that ends on it never
// reads a partial window as the whole result.
func (r *Run) waitDemand(ctx context.Context, rows, bytes int64, ready func()) bool {
	if !r.pager.satisfied(rows, bytes) {
		return true
	}

	r.update(func(s *RunSnapshot) { s.More, s.LoadingMore = true, false })
	ready()

	for r.pager.satisfied(rows, bytes) {
		select {
		case <-ctx.Done():
			return false
		case <-r.pager.demand:
		}
	}

	r.update(func(s *RunSnapshot) { s.LoadingMore = true })

	return true
}

// fetchInBackground runs fetch on its own goroutine and returns when the
// first window is loaded (ready called), the fetch ends, or it fails before
// the window. Later errors are recorded on the snapshot (FetchErr).
func (r *Run) fetchInBackground(fetch func(ready func()) error) error {
	first := make(chan error, 1)

	var (
		once       sync.Once
		afterFirst atomic.Bool
	)

	ready := func() {
		once.Do(func() {
			afterFirst.Store(true)
			first <- nil
		})
	}

	r.pager.wg.Go(func() {
		err := fetch(ready)

		r.update(func(s *RunSnapshot) {
			s.More, s.LoadingMore = false, false
			if err != nil && afterFirst.Load() {
				s.FetchErr = err
			}
		})

		once.Do(func() { first <- err })
	})

	return <-first
}
