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
// bridges using it and by the handles AcquireCurrent gave out. A bridge
// opened after the options change gets a new store; the old one is closed
// when its last bridge closes and its last handle is released. The current
// store stays open for the next bridge until the last bridge closes; then
// it closes too, once no handle holds it, so no store outlives every
// window. Prime keeps the current store open with no bridge until one
// opens.
//
// The current store is also the catalog index coordinator: it alone runs
// bqlang's background indexer with the configuration SetIndexConfig gives.
// A store that stops being current turns passive (its indexer releases the
// cross-process lease), so one process never runs two indexers, and the
// index status subscribers follow the current store.
type SharedStores struct {
	coordMu sync.Mutex // serializes coordinator transitions

	mu        sync.Mutex
	entries   []*sharedStore // the last one is current
	log       *slog.Logger
	storeOpts []catalog.StoreOption
	// idle is set when the last bridge closes: the current store then
	// closes as soon as no handle holds it. The next acquire clears it.
	idle bool
	// closing counts the goroutines closing stores (closed).
	closing sync.WaitGroup

	index    catalog.IndexConfig
	subs     map[int]func() // SubscribeIndex
	nextSub  int
	unsubCur func() // the current store's status subscription
	watched  *catalog.Store
}

type sharedStore struct {
	opts  *bqconfig.LSPOptions
	store *catalog.Store
	users int // bridges, and Prime while it runs
	holds int // AcquireCurrent handles and the wrappers' calls in flight
}

// NewSharedStores returns an empty set; log (nil: discarded) and opts go to
// the stores it makes.
func NewSharedStores(log *slog.Logger, opts ...catalog.StoreOption) *SharedStores {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	return &SharedStores{log: log, storeOpts: slices.Clone(opts)}
}

// acquire returns the store for opts, making it if no store has those
// options, and a release func for the bridge's Close.
func (ss *SharedStores) acquire(opts *bqconfig.LSPOptions) (*catalog.Store, func(), error) {
	e, err := ss.use(opts)
	if err != nil {
		return nil, nil, err
	}

	var once sync.Once

	return e.store, func() { once.Do(func() { ss.release(e, true) }) }, nil
}

// use makes the store for opts current, making it if no store has those
// options, and counts one user of it; release(e, …) gives it back.
func (ss *SharedStores) use(opts *bqconfig.LSPOptions) (*sharedStore, error) {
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
		storeOpts := make([]catalog.StoreOption, 0, 3+len(ss.storeOpts))
		storeOpts = append(storeOpts, catalog.WithLogger(ss.log), stores.option(), catalog.WithIndexConfig(passive(ss.index)))
		storeOpts = append(storeOpts, ss.storeOpts...)

		st, err := catalog.NewStore(opts, storeOpts...)
		if err != nil {
			ss.mu.Unlock()

			return nil, fmt.Errorf("editor: shared catalog store: %w", err)
		}

		e = &sharedStore{opts: opts, store: st}
		ss.entries = append(ss.entries, e)
	}

	e.users++
	ss.idle = false
	u := ss.closeUnusedLocked()
	ss.mu.Unlock()

	// The current store coordinates the index; the one it replaces turns
	// passive, as every other store was made.
	ss.syncCoordinator(false)
	ss.closed(u)

	return e, nil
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
	e, err := ss.use(opts)
	if err != nil {
		return err
	}

	ss.release(e, false)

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
// none open). Nothing holds it for the caller, so it may close at any
// time: use it only for a quick read that tolerates a closed store, such
// as its index status. A caller that keeps using the store takes
// AcquireCurrent.
func (ss *SharedStores) Current() *catalog.Store {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	if len(ss.entries) == 0 {
		return nil
	}

	return ss.entries[len(ss.entries)-1].store
}

// AcquireCurrent returns the index coordinator (nil: none open) and a
// release func; the store stays open until release runs, even when the
// options change or the last bridge closes meanwhile. release is safe to
// call more than once and from any goroutine.
func (ss *SharedStores) AcquireCurrent() (*catalog.Store, func()) {
	e := ss.hold()
	if e == nil {
		return nil, func() {}
	}

	var once sync.Once

	return e.store, func() { once.Do(func() { ss.unhold(e) }) }
}

// hold counts one hold on the current store (nil: none open); unhold gives
// it back. The wrappers below use the pair around one call, without
// AcquireCurrent's closure.
func (ss *SharedStores) hold() *sharedStore {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	if len(ss.entries) == 0 {
		return nil
	}

	e := ss.entries[len(ss.entries)-1]
	e.holds++

	return e
}

func (ss *SharedStores) unhold(e *sharedStore) {
	ss.mu.Lock()
	e.holds--
	u := ss.closeUnusedLocked()
	ss.mu.Unlock()

	ss.closed(u)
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

// release gives back one user of e; bridge says the user was a bridge,
// whose close may be the last one.
func (ss *SharedStores) release(e *sharedStore, bridge bool) {
	ss.mu.Lock()

	e.users--
	if bridge && !slices.ContainsFunc(ss.entries, func(c *sharedStore) bool { return c.users > 0 }) {
		ss.idle = true
	}

	u := ss.closeUnusedLocked()
	ss.mu.Unlock()

	ss.closed(u)
}

// unused is what closeUnusedLocked took out of the set, for closed to
// finish once ss.mu is released.
type unused struct {
	stores []*catalog.Store
	// unsub cancels the status subscription of the last store (nil: a
	// store is still open).
	unsub func()
}

// closeUnusedLocked takes out the stores no bridge uses and no handle
// holds, except the current one, which the next bridge reuses until the
// last bridge closes (idle). It closes none: a store's Close waits for its
// goroutines, one of which may be calling notifyIndex, which takes ss.mu.
// closed does that after ss.mu is released.
func (ss *SharedStores) closeUnusedLocked() unused {
	var u unused

	kept := ss.entries[:0]

	for i, e := range ss.entries {
		if e.users > 0 || e.holds > 0 || (i == len(ss.entries)-1 && !ss.idle) {
			kept = append(kept, e)

			continue
		}

		u.stores = append(u.stores, e.store)
	}

	clear(ss.entries[len(kept):])
	ss.entries = kept

	if len(kept) == 0 && ss.watched != nil {
		u.unsub, ss.unsubCur, ss.watched = ss.unsubCur, nil, nil
		if u.unsub == nil {
			u.unsub = func() {}
		}
	}

	return u
}

// closeStore closes a store taken out of the set (tests replace it).
var closeStore = (*catalog.Store).Close

// closed finishes what closeUnusedLocked took out, without ss.mu: it
// cancels the last store's status subscription and tells the index
// subscribers, whose status now reads no store, then closes the stores on
// a goroutine, since Close waits for the store's goroutines and the caller
// may be the main thread.
func (ss *SharedStores) closed(u unused) {
	if u.unsub != nil {
		u.unsub()
		ss.notifyIndex()
	}

	if len(u.stores) == 0 {
		return
	}

	closeFn := closeStore
	ss.closing.Go(func() {
		for _, st := range u.stores {
			if err := closeFn(st); err != nil {
				ss.log.Warn("editor: closing a shared catalog store", slog.Any("error", err))
			}
		}
	})
}

// SharedStore returns the default catalog store the server was given (nil:
// it made its own).
func (b *Bridge) SharedStore() *catalog.Store { return b.opts.LSP.Store }

// WaitClosing waits until the stores being closed (on their goroutines,
// see closed) have closed, or ctx ends; it returns ctx's error then. App
// quit calls it with a short deadline, so a store's disk cache is flushed
// and its lease released before the process exits.
func (ss *SharedStores) WaitClosing(ctx context.Context) error {
	done := make(chan struct{})

	go func() {
		ss.closing.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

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
	if e := ss.hold(); e != nil {
		e.store.PutProjects(projects)
		ss.unhold(e)
	}
}

// PutDatasetList hands a project's dataset list to the coordinator.
func (ss *SharedStores) PutDatasetList(project string, datasets []catalog.DatasetSummary) {
	if e := ss.hold(); e != nil {
		e.store.PutDatasetList(project, datasets)
		ss.unhold(e)
	}
}

// PutTableList hands a dataset's table list to the coordinator.
func (ss *SharedStores) PutTableList(project, dataset string, tables []catalog.TableSummary) {
	if e := ss.hold(); e != nil {
		e.store.PutTableList(project, dataset, tables)
		ss.unhold(e)
	}
}

// PutRoutineList hands a dataset's routine list to the coordinator.
func (ss *SharedStores) PutRoutineList(project, dataset string, routines []catalog.ObjectSummary) {
	if e := ss.hold(); e != nil {
		e.store.PutRoutineList(project, dataset, routines)
		ss.unhold(e)
	}
}

// PutModelList hands a dataset's model list to the coordinator.
func (ss *SharedStores) PutModelList(project, dataset string, models []catalog.ObjectSummary) {
	if e := ss.hold(); e != nil {
		e.store.PutModelList(project, dataset, models)
		ss.unhold(e)
	}
}

// RecordDatasetHit tells the coordinator a dataset was used. It only
// buffers; bqlang writes the hits on its own goroutine, so the main thread
// may call it.
func (ss *SharedStores) RecordDatasetHit(project, dataset string) {
	if e := ss.hold(); e != nil {
		e.store.RecordDatasetHit(project, dataset)
		ss.unhold(e)
	}
}

// Search searches the coordinator's catalog index (an empty result with
// no store yet). Safe from any goroutine.
func (ss *SharedStores) Search(ctx context.Context, req catalog.SearchRequest, onUpdate func(catalog.SearchUpdate)) catalog.SearchUpdate {
	e := ss.hold()
	if e == nil {
		return catalog.SearchUpdate{Phase: catalog.SearchPhaseDone}
	}
	defer ss.unhold(e)

	return e.store.Search(ctx, req, onUpdate)
}

// Prefetch asks the coordinator to list a project or dataset soon.
func (ss *SharedStores) Prefetch(scope catalog.IndexScope) {
	if e := ss.hold(); e != nil {
		e.store.Prefetch(scope)
		ss.unhold(e)
	}
}
