package editor

import (
	"fmt"
	"log/slog"
	"reflect"
	"sync"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"
)

// SharedStores gives the bqls servers of several editors (one per window)
// one default catalog store, so a table schema fetched in one window serves
// them all. A server still makes its own store for a document whose
// configuration selects another catalog, and after ConfigureLSP changes
// the default (the store key in bqls changes); the pruner covers those.
//
// Each store is made for one set of default options and counted by the
// bridges using it. A bridge opened after the options change gets a new
// store; the old one is closed when its last bridge closes. Every store
// but the current one has a bridge, so there are at most one more stores
// than open bridges.
type SharedStores struct {
	mu      sync.Mutex
	entries []*sharedStore // the last one is current
	log     *slog.Logger
}

type sharedStore struct {
	opts  *bqconfig.LSPOptions
	store *catalog.Store
	users int
}

// NewSharedStores returns an empty set; log (nil: discarded) goes to the
// stores it makes.
func NewSharedStores(log *slog.Logger) *SharedStores {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	return &SharedStores{log: log}
}

// acquire returns the store for opts, making it if no store has those
// options, and a release func for the bridge's Close.
func (ss *SharedStores) acquire(opts *bqconfig.LSPOptions) (*catalog.Store, func(), error) {
	if opts == nil {
		opts = bqconfig.DefaultLSPOptions()
	}

	ss.mu.Lock()
	defer ss.mu.Unlock()

	var e *sharedStore

	for _, c := range ss.entries {
		if reflect.DeepEqual(c.opts, opts) {
			e = c

			break
		}
	}

	if e == nil {
		st, err := catalog.NewStore(opts, catalog.WithLogger(ss.log), stores.option())
		if err != nil {
			return nil, nil, fmt.Errorf("editor: shared catalog store: %w", err)
		}

		e = &sharedStore{opts: opts, store: st}
		ss.entries = append(ss.entries, e)
		ss.closeUnusedLocked()
	}

	e.users++

	var once sync.Once

	return e.store, func() { once.Do(func() { ss.release(e) }) }, nil
}

func (ss *SharedStores) release(e *sharedStore) {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	e.users--
	ss.closeUnusedLocked()
}

// closeUnusedLocked closes the stores no bridge uses, except the current
// one, which the next bridge reuses.
func (ss *SharedStores) closeUnusedLocked() {
	kept := ss.entries[:0]

	for i, e := range ss.entries {
		if e.users > 0 || i == len(ss.entries)-1 {
			kept = append(kept, e)

			continue
		}

		if err := e.store.Close(); err != nil {
			ss.log.Warn("editor: closing a shared catalog store", slog.Any("error", err))
		}
	}

	clear(ss.entries[len(kept):])
	ss.entries = kept
}

// SharedStore returns the default catalog store the server was given (nil:
// it made its own).
func (b *Bridge) SharedStore() *catalog.Store { return b.opts.LSP.Store }

// Len reports how many stores are open (tests and smoke checks).
func (ss *SharedStores) Len() int {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	return len(ss.entries)
}
