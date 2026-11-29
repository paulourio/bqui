package editor

import (
	"testing"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/lsp"
)

func newSharedBridge(t *testing.T, ss *SharedStores, opts *bqconfig.LSPOptions) *Bridge {
	t.Helper()

	b, err := New(Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: opts},
		Eval:     func(string) {},
		Schedule: func(fn func()) { fn() },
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
