package editor

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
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
//
// The current store is also the catalog index coordinator: it alone runs
// bqlang's background indexer with the configuration SetIndexConfig gives.
// A store that stops being current turns passive (its indexer releases the
// cross-process lease), so one process never runs two indexers, and the
// index status subscribers follow the current store.
type SharedStores struct {
	coordMu sync.Mutex // serializes coordinator transitions

	mu      sync.Mutex
	entries []*sharedStore // the last one is current
	log     *slog.Logger

	index    catalog.IndexConfig
	subs     map[int]func() // SubscribeIndex
	nextSub  int
	unsubCur func() // the current store's status subscription
	watched  *catalog.Store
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

	i := slices.IndexFunc(ss.entries, func(c *sharedStore) bool { return reflect.DeepEqual(c.opts, opts) })

	var e *sharedStore

	if i >= 0 {
		// The latest options are these again: their store becomes
		// current (and the index coordinator).
		e = ss.entries[i]
		ss.entries = append(slices.Delete(ss.entries, i, i+1), e)
	} else {
		st, err := catalog.NewStore(opts, catalog.WithLogger(ss.log), stores.option(), catalog.WithIndexConfig(passive(ss.index)))
		if err != nil {
			ss.mu.Unlock()

			return nil, nil, fmt.Errorf("editor: shared catalog store: %w", err)
		}

		e = &sharedStore{opts: opts, store: st}
		ss.entries = append(ss.entries, e)
	}

	e.users++
	ss.closeUnusedLocked()
	ss.mu.Unlock()

	// The current store coordinates the index; the one it replaces turns
	// passive, as every other store was made.
	ss.syncCoordinator(false)

	var once sync.Once

	return e.store, func() { once.Do(func() { ss.release(e) }) }, nil
}

// passive is cfg with the indexer off, for stores that only serve bqls.
func passive(cfg catalog.IndexConfig) catalog.IndexConfig {
	cfg.Enabled = false

	return cfg
}

// syncCoordinator makes the current store the index coordinator with the
// latest config, passivating any previously watched store and moving the
// status subscription atomically under coordMu.
func (ss *SharedStores) syncCoordinator(force bool) {
	ss.coordMu.Lock()
	defer ss.coordMu.Unlock()

	ss.mu.Lock()

	var cur *catalog.Store
	if n := len(ss.entries); n > 0 {
		cur = ss.entries[n-1].store
	}

	watched := ss.watched
	cfg := ss.index
	ss.mu.Unlock()

	if cur == nil || (!force && watched == cur) {
		return
	}

	if watched != nil && watched != cur {
		watched.SetIndexConfig(passive(cfg)) // nil-safe; a closed store ignores it
	}

	cur.SetIndexConfig(cfg)

	if cfg.Enabled {
		cur.StartBackgroundIndex()
	}

	var old func()

	if watched != cur {
		unsub := cur.SubscribeIndexStatus(ss.notifyIndex)

		ss.mu.Lock()
		old = ss.unsubCur
		ss.unsubCur, ss.watched = unsub, cur
		ss.mu.Unlock()
	}

	if old != nil {
		old()
	}

	ss.notifyIndex() // the status now comes from another store or config
}

// Prime makes the store for opts current without a bridge, as the next
// bridge with those options would: the index moves to it at once instead
// of waiting for a window to open an editor. The store stays open as the
// current one.
func (ss *SharedStores) Prime(opts *bqconfig.LSPOptions) error {
	_, release, err := ss.acquire(opts)
	if err != nil {
		return err
	}

	release()

	return nil
}

// SetIndexConfig sets the catalog index configuration. The current store
// applies it at once (starting or stopping its indexer); a store made
// later starts with it. Safe from any goroutine.
func (ss *SharedStores) SetIndexConfig(cfg catalog.IndexConfig) {
	ss.mu.Lock()
	ss.index = cfg
	hasEntries := len(ss.entries) > 0
	ss.mu.Unlock()

	if hasEntries {
		ss.syncCoordinator(true)
	}
}

// Current returns the index coordinator, the store new bridges get (nil:
// no bridge has opened yet).
func (ss *SharedStores) Current() *catalog.Store {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	if len(ss.entries) == 0 {
		return nil
	}

	return ss.entries[len(ss.entries)-1].store
}

// SubscribeIndex calls fn whenever the coordinator's index status changes,
// and when another store becomes the coordinator. fn runs on the
// indexer's goroutine or the caller of SetIndexConfig: it must not block,
// and must not close stores.
func (ss *SharedStores) SubscribeIndex(fn func()) (unsubscribe func()) {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	if ss.subs == nil {
		ss.subs = map[int]func(){}
	}

	id := ss.nextSub
	ss.nextSub++
	ss.subs[id] = fn

	return func() {
		ss.mu.Lock()
		delete(ss.subs, id)
		ss.mu.Unlock()
	}
}

func (ss *SharedStores) notifyIndex() {
	ss.mu.Lock()
	fns := make([]func(), 0, len(ss.subs))

	for _, fn := range ss.subs {
		fns = append(fns, fn)
	}
	ss.mu.Unlock()

	for _, fn := range fns {
		fn()
	}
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

// PutProjects hands the app's project list to the coordinator, the store
// the catalog index runs in. It and the other seeding methods below do
// nothing before the first store exists, and are safe from any goroutine.
func (ss *SharedStores) PutProjects(projects []catalog.ProjectSummary) {
	if st := ss.Current(); st != nil {
		st.PutProjects(projects)
	}
}

// PutDatasetList hands a project's dataset list to the coordinator.
func (ss *SharedStores) PutDatasetList(project string, datasets []catalog.DatasetSummary) {
	if st := ss.Current(); st != nil {
		st.PutDatasetList(project, datasets)
	}
}

// PutTableList hands a dataset's table list to the coordinator.
func (ss *SharedStores) PutTableList(project, dataset string, tables []catalog.TableSummary) {
	if st := ss.Current(); st != nil {
		st.PutTableList(project, dataset, tables)
	}
}

// PutRoutineList hands a dataset's routine list to the coordinator.
func (ss *SharedStores) PutRoutineList(project, dataset string, routines []catalog.ObjectSummary) {
	if st := ss.Current(); st != nil {
		st.PutRoutineList(project, dataset, routines)
	}
}

// PutModelList hands a dataset's model list to the coordinator.
func (ss *SharedStores) PutModelList(project, dataset string, models []catalog.ObjectSummary) {
	if st := ss.Current(); st != nil {
		st.PutModelList(project, dataset, models)
	}
}

// RecordDatasetHit tells the coordinator a dataset was used. It only
// buffers; bqlang writes the hits on its own goroutine, so the main thread
// may call it.
func (ss *SharedStores) RecordDatasetHit(project, dataset string) {
	if st := ss.Current(); st != nil {
		st.RecordDatasetHit(project, dataset)
	}
}

// Search searches the coordinator's catalog index (an empty result with
// no store yet). Safe from any goroutine.
func (ss *SharedStores) Search(ctx context.Context, req catalog.SearchRequest, onUpdate func(catalog.SearchUpdate)) catalog.SearchUpdate {
	st := ss.Current()
	if st == nil {
		return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone}
	}

	return st.Search(ctx, req, onUpdate)
}

// Prefetch asks the coordinator to list a project or dataset soon.
func (ss *SharedStores) Prefetch(scope catalog.IndexScope) {
	if st := ss.Current(); st != nil {
		st.Prefetch(scope)
	}
}
