package editor

import (
	"sync/atomic"
	"testing"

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

	// Control: the current store has no bridge left and stays open.
	_ = c.Close()

	if ss.Len() != 1 {
		t.Errorf("current store with no bridge: %d open, want 1", ss.Len())
	}

	d := newSharedBridge(t, ss, projectOptions("p2"))
	defer d.Close()

	if d.opts.LSP.Store != c.opts.LSP.Store {
		t.Error("a later bridge did not reuse the current store")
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
