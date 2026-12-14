package editor

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
	"github.com/paulourio/bqlang/lsp"
)

func newSharedBridge(t *testing.T, ss *SharedStores, opts *bqconfig.LSPOptions) *Bridge {
	t.Helper()

	b, err := New(Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: opts},
		Eval:     func(string) {},
		Schedule: func(fn func()) bool { fn(); return true },
		Stores:   ss,
	})
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func projectOptions(project string) *bqconfig.LSPOptions {
	o := bqconfig.DefaultLSPOptions()
	o.DefaultProject = project

	return o
}

// Bridges with the same default options share one store; a change of
// options gives later bridges a new one, and the old store closes with its
// last bridge. The current store stays for the next bridge.
func TestSharedStoresFollowBridges(t *testing.T) {
	ss := NewSharedStores(nil)

	a := newSharedBridge(t, ss, projectOptions("p1"))
	b := newSharedBridge(t, ss, projectOptions("p1"))

	if a.opts.LSP.Store == nil || a.opts.LSP.Store != b.opts.LSP.Store || ss.Len() != 1 {
		t.Fatalf("same options: stores %p %p, %d open; want one shared", a.opts.LSP.Store, b.opts.LSP.Store, ss.Len())
	}

	c := newSharedBridge(t, ss, projectOptions("p2"))
	if c.opts.LSP.Store == a.opts.LSP.Store || ss.Len() != 2 {
		t.Fatalf("new options: shares the old store %v, %d open; want a second store", c.opts.LSP.Store == a.opts.LSP.Store, ss.Len())
	}

	_ = a.Close()

	if ss.Len() != 2 {
		t.Errorf("after one of two p1 bridges closed: %d stores open, want 2", ss.Len())
	}

	_ = b.Close()
	_ = b.Close() // a second Close gives nothing back again

	if ss.Len() != 1 {
		t.Errorf("after the last p1 bridge closed: %d stores open, want 1 (p2)", ss.Len())
	}

	// Control: the current store stays for the next bridge while one is
	// open.
	d := newSharedBridge(t, ss, projectOptions("p2"))
	if d.opts.LSP.Store != c.opts.LSP.Store {
		t.Error("a later bridge did not reuse the current store")
	}

	_ = c.Close()
	_ = d.Close()

	if ss.Len() != 0 {
		t.Errorf("after the last bridge closed: %d stores open, want 0", ss.Len())
	}
}

// Without SharedStores each bridge's server makes its own store.
func TestBridgeWithoutSharedStores(t *testing.T) {
	b := newSharedBridge(t, nil, projectOptions("p1"))
	defer b.Close()

	if b.opts.LSP.Store != nil {
		t.Error("a bridge without SharedStores was given a store")
	}
}

// The current store coordinates the catalog index: it takes the config
// SetIndexConfig gives, and when an options change makes a new store
// current, the new one takes the index over and the old one turns
// passive. A store made after SetIndexConfig starts with the config.
// (BigQuery API calls are off in these options, so no indexer runs.)
func TestSharedStoresIndexCoordinator(t *testing.T) {
	ss := NewSharedStores(nil)
	on := catalog.DefaultIndexConfig()
	on.Enabled = true

	if ss.Current() != nil {
		t.Fatal("a coordinator before any bridge opened")
	}

	ss.SetIndexConfig(on) // remembered until a store exists

	a := newSharedBridge(t, ss, projectOptions("p1"))
	defer a.Close()

	first := ss.Current()
	if first != a.opts.LSP.Store || !first.CatalogIndexStatus().Enabled {
		t.Fatalf("first store: current %v, index enabled %v; want the bridge's store, enabled",
			first == a.opts.LSP.Store, first.CatalogIndexStatus().Enabled)
	}

	b := newSharedBridge(t, ss, projectOptions("p2"))
	defer b.Close()

	second := ss.Current()
	if second == first || second != b.opts.LSP.Store {
		t.Fatal("the new options' store did not become the coordinator")
	}

	if !second.CatalogIndexStatus().Enabled || first.CatalogIndexStatus().Enabled {
		t.Fatalf("after the hand-over: new enabled %v, old enabled %v; want true, false",
			second.CatalogIndexStatus().Enabled, first.CatalogIndexStatus().Enabled)
	}

	// Control: another bridge with the current options changes nothing.
	d := newSharedBridge(t, ss, projectOptions("p2"))
	defer d.Close()

	if ss.Current() != second || first.CatalogIndexStatus().Enabled {
		t.Fatal("a bridge with the current options moved the index")
	}

	// The options go back to p1: its store, still open for a, becomes
	// current again and takes the index back.
	c := newSharedBridge(t, ss, projectOptions("p1"))
	defer c.Close()

	if ss.Current() != first || !first.CatalogIndexStatus().Enabled || second.CatalogIndexStatus().Enabled {
		t.Fatalf("back to p1: current is first %v, first enabled %v, second enabled %v; want true, true, false",
			ss.Current() == first, first.CatalogIndexStatus().Enabled, second.CatalogIndexStatus().Enabled)
	}

	off := on
	off.Enabled = false
	ss.SetIndexConfig(off)

	if first.CatalogIndexStatus().Enabled {
		t.Fatal("SetIndexConfig(off) left the coordinator enabled")
	}
}

// Prime makes the store for new options the coordinator before any
// bridge asks for it; the store stays open with no bridge.
func TestSharedStoresPrime(t *testing.T) {
	ss := NewSharedStores(nil)
	on := catalog.DefaultIndexConfig()
	on.Enabled = true
	ss.SetIndexConfig(on)

	a := newSharedBridge(t, ss, projectOptions("p1"))
	defer a.Close()

	if err := ss.Prime(projectOptions("p2")); err != nil {
		t.Fatal(err)
	}

	cur := ss.Current()
	if cur == a.opts.LSP.Store || ss.Len() != 2 || !cur.CatalogIndexStatus().Enabled || a.opts.LSP.Store.CatalogIndexStatus().Enabled {
		t.Fatalf("after Prime(p2): new current %v, %d stores, new enabled %v, old enabled %v",
			cur != a.opts.LSP.Store, ss.Len(), cur.CatalogIndexStatus().Enabled, a.opts.LSP.Store.CatalogIndexStatus().Enabled)
	}

	b := newSharedBridge(t, ss, projectOptions("p2"))
	defer b.Close()

	if b.opts.LSP.Store != cur {
		t.Fatal("a bridge with the primed options did not get the primed store")
	}
}

// Index subscribers hear status changes of the current store and the
// hand-over to a new one; after unsubscribing they hear nothing.
func TestSharedStoresSubscribeIndex(t *testing.T) {
	ss := NewSharedStores(nil)

	var calls atomic.Int64

	unsub := ss.SubscribeIndex(func() { calls.Add(1) })

	a := newSharedBridge(t, ss, projectOptions("p1"))
	defer a.Close()

	if calls.Load() == 0 {
		t.Fatal("no call when the first store became the coordinator")
	}

	n := calls.Load()
	cfg := catalog.DefaultIndexConfig()
	cfg.Enabled = true
	ss.SetIndexConfig(cfg)

	if calls.Load() == n {
		t.Fatal("no call on SetIndexConfig")
	}

	n = calls.Load()
	b := newSharedBridge(t, ss, projectOptions("p2"))
	defer b.Close()

	if calls.Load() == n {
		t.Fatal("no call on the hand-over to a new store")
	}

	unsub()

	n = calls.Load()
	ss.SetIndexConfig(catalog.DefaultIndexConfig())

	if calls.Load() != n {
		t.Fatal("a call after unsubscribing")
	}
}

// catalogStoreGoroutines counts the goroutines running in a catalog store
// or its indexer.
func catalogStoreGoroutines() int {
	buf := make([]byte, 4<<20)
	stacks := string(buf[:runtime.Stack(buf, true)])
	n := 0

	for block := range strings.SplitSeq(stacks, "\n\n") {
		if strings.Contains(block, "bqlang/catalog.(*Store).") || strings.Contains(block, "bqlang/catalog.(*catalogIndexer).") {
			n++
		}
	}

	return n
}

func indexedOptions(project, dir string) *bqconfig.LSPOptions {
	o := bqconfig.DefaultLSPOptions()
	o.DefaultProject = project
	o.CacheDir = dir
	o.BigQueryAPIEnabled = true

	return o
}

func searchHits(st *catalog.Store, query string) int {
	return len(st.Search(context.Background(), catalog.SearchRequest{Query: query, LocalOnly: true}, nil).Hits)
}

// A store held with AcquireCurrent (Telescope, the INFORMATION_SCHEMA
// refresh) stays open when the options change and every bridge closes, and
// closes on release. Once the last bridge has closed and every handle is
// released, no store and none of its goroutines are left. It used to hand
// out Current(), which Prime closed under the reader (searches found
// nothing), and to keep the last store and its 11 goroutines forever.
func TestSharedStoresHeldStoreOutlivesItsBridges(t *testing.T) {
	baseline := catalogStoreGoroutines()
	dir := t.TempDir()
	ss := NewSharedStores(nil)

	cfg := catalog.DefaultIndexConfig()
	cfg.Enabled = true
	ss.SetIndexConfig(cfg)

	if err := ss.Prime(indexedOptions("proj-1", dir)); err != nil {
		t.Fatal(err)
	}

	held, release := ss.AcquireCurrent()
	if held == nil {
		t.Fatal("AcquireCurrent after Prime returned no store")
	}

	held.PutProjects([]catalog.ProjectSummary{{ID: "seed-proj-alpha"}})

	if n := searchHits(held, "seed-proj-alpha"); n == 0 {
		t.Fatal("control: the held store finds nothing before the options change")
	}

	// The options change; a bridge on them opens and closes, the last one.
	if err := ss.Prime(indexedOptions("proj-2", dir)); err != nil {
		t.Fatal(err)
	}

	b := newSharedBridge(t, ss, indexedOptions("proj-2", dir))
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	held.PutProjects([]catalog.ProjectSummary{{ID: "after-change-proj"}})

	if n := searchHits(held, "after-change-proj"); n == 0 {
		t.Fatal("the held store was closed under its reader: Search finds nothing")
	}

	if ss.Len() != 1 {
		t.Fatalf("with one handle out after the last bridge closed: %d stores open, want 1 (the held one)", ss.Len())
	}

	release()
	release() // a second release gives nothing back again

	if ss.Len() != 0 {
		t.Fatalf("after the last bridge closed and the handle was released: %d stores open, want 0", ss.Len())
	}

	if st, rel := ss.AcquireCurrent(); st != nil {
		rel()
		t.Fatal("AcquireCurrent with no store open returned one")
	}

	deadline := time.Now().Add(5 * time.Second)
	for catalogStoreGoroutines() > baseline && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	if n := catalogStoreGoroutines(); n > baseline {
		t.Fatalf("%d catalog store goroutines left after every store closed, baseline %d", n, baseline)
	}
}

// The package's wrappers hold the current store for the call, so a
// search that runs while the last bridge closes still finishes on an open
// store, and the store closes after it.
func TestSharedStoresWrapperHoldsForTheCall(t *testing.T) {
	ss := NewSharedStores(nil)
	b := newSharedBridge(t, ss, projectOptions("p1"))

	ss.PutProjects([]catalog.ProjectSummary{{ID: "wrapped-proj"}})

	var updates int

	ss.Search(context.Background(), catalog.SearchRequest{Query: "wrapped-proj", LocalOnly: true}, func(catalog.SearchUpdate) {
		if updates == 0 {
			_ = b.Close() // the last bridge closes mid-search

			if ss.Len() != 1 {
				t.Errorf("mid-search after the last bridge closed: %d stores open, want 1", ss.Len())
			}
		}

		updates++
	})

	if updates == 0 {
		t.Fatal("Search reported no update")
	}

	if ss.Len() != 0 {
		t.Fatalf("after the search: %d stores open, want 0", ss.Len())
	}
}

// A store's Close waits for its goroutines, and the one notifying index
// status subscribers calls back into SharedStores (notifyIndex takes
// ss.mu). Closing a store while holding ss.mu deadlocked the main thread
// when the last window closed during indexing. The fake Close here does
// what that goroutine does, a call that takes ss.mu, and waits for it.
func TestSharedStoresCloseOutsideTheirLock(t *testing.T) {
	ss := NewSharedStores(nil)

	var notified, closedStores atomic.Int64

	orig := closeStore
	closeStore = func(st *catalog.Store) error {
		done := make(chan struct{})

		go func() {
			defer close(done)

			ss.notifyIndex() // as the store's status goroutine does
			notified.Add(1)
		}()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("Close waited on a notifier blocked on SharedStores' lock")
		}

		closedStores.Add(1)

		return orig(st)
	}

	t.Cleanup(func() { closeStore = orig })

	a := newSharedBridge(t, ss, projectOptions("p1"))
	b := newSharedBridge(t, ss, projectOptions("p2")) // p1's store turns unused once a closes

	_ = a.Close()
	_ = b.Close() // the last bridge: p2's store closes too

	done := make(chan struct{})

	go func() {
		ss.closing.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		// Leave the deadlocked goroutines behind rather than hang the run.
		t.Fatal("stores still closing after 10 s")
	}

	if n := closedStores.Load(); n != 2 || notified.Load() != 2 {
		t.Errorf("closed %d stores, %d notifications ran; want 2 and 2", n, notified.Load())
	}

	if ss.Len() != 0 {
		t.Errorf("%d stores open, want 0", ss.Len())
	}
}

// WaitClosing waits for the stores being closed in the background, up to
// its context's deadline: quit calls it so a store finishes closing
// before the process exits. A close that takes longer than the deadline
// returns the context's error; once it ends, a second wait returns at
// once (control).
func TestSharedStoresWaitClosing(t *testing.T) {
	ss := NewSharedStores(nil)
	gate := make(chan struct{})

	orig := closeStore
	closeStore = func(st *catalog.Store) error {
		<-gate

		return orig(st)
	}

	t.Cleanup(func() { closeStore = orig })

	b := newSharedBridge(t, ss, projectOptions("p1"))
	_ = b.Close() // the last bridge: its store closes in the background

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	if err := ss.WaitClosing(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitClosing with the close held = %v, want the deadline", err)
	}

	close(gate)

	ctx2, cancel2 := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel2()

	if err := ss.WaitClosing(ctx2); err != nil {
		t.Fatalf("WaitClosing after the close went on = %v, want nil", err)
	}
}

// Two Prime calls for different stores, run at once, leave the index status
// watcher on the store Current returns.
func TestSharedStoresPrimeKeepsWatchedCurrent(t *testing.T) {
	ss := NewSharedStores(nil)
	optsA := bqconfig.DefaultLSPOptions()
	optsA.DefaultProject = "proj-fast-a"
	optsB := bqconfig.DefaultLSPOptions()
	optsB.DefaultProject = "proj-fast-b"

	// Both stores held open, as two editor windows with different default projects hold them.
	stA, relA, err := ss.acquire(optsA)
	if err != nil {
		t.Fatal(err)
	}
	defer relA()

	stB, relB, err := ss.acquire(optsB)
	if err != nil {
		t.Fatal(err)
	}
	defer relB()

	_ = stA
	_ = stB

	ss.SetIndexConfig(catalog.IndexConfig{Enabled: false})

	for trial := range 2000 {
		var wg sync.WaitGroup

		wg.Add(2)

		go func() {
			defer wg.Done()

			_ = ss.Prime(optsA)
		}()

		go func() {
			defer wg.Done()

			_ = ss.Prime(optsB)
		}()

		wg.Wait()

		cur := ss.Current()

		ss.mu.Lock()
		watched := ss.watched
		ss.mu.Unlock()

		if watched != cur {
			t.Fatalf("trial %d: Current() is %p but the index status watcher is on %p", trial, cur, watched)
		}
	}
}
