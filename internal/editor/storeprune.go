package editor

import (
	"sync"
	"time"
	"weak"

	"github.com/paulourio/bqlang/catalog"
)

const (
	// storePruneInterval is how often expired catalog metadata is dropped.
	storePruneInterval = 10 * time.Minute
	// maxTrackedStores bounds the stores the pruner remembers. A server
	// makes one store per catalog configuration (billing project, offline
	// mode), so a session reaches it only after dozens of switches; the
	// oldest are forgotten first, and the server drops those anyway.
	maxTrackedStores = 64
)

// storePruner calls PruneExpired on every catalog store the bqls servers
// create. A store keeps each table schema, dataset list and table list it
// has fetched until something prunes it, and bqls never does, so without
// this the metadata of every table looked up stays in memory until quit.
// Pruning bounds it to what was fetched within the cache TTL (one day by
// default); the entry count inside the TTL is bqlang's to cap.
//
// The pruner holds stores weakly: a store the server drops is collected,
// then forgotten here.
type storePruner struct {
	mu      sync.Mutex
	stores  []weak.Pointer[catalog.Store]
	started bool
	// every starts the background loop; tests replace it.
	every func(d time.Duration, fn func())
}

// stores prunes the catalog stores of every Bridge in the process.
var stores = &storePruner{every: everyInBackground}

// option returns the StoreOption that registers each new store.
func (p *storePruner) option() catalog.StoreOption {
	return func(s *catalog.Store) { p.add(s) }
}

func (p *storePruner) add(s *catalog.Store) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.compactLocked()

	if len(p.stores) >= maxTrackedStores {
		p.stores = append(p.stores[:0], p.stores[1:]...)
	}

	p.stores = append(p.stores, weak.Make(s))

	if !p.started {
		p.started = true
		p.every(storePruneInterval, p.prune)
	}
}

// prune drops expired entries from every live store.
func (p *storePruner) prune() {
	for _, s := range p.live() {
		s.PruneExpired()
	}
}

// live returns the stores not yet collected, forgetting the others.
func (p *storePruner) live() []*catalog.Store {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.compactLocked()

	out := make([]*catalog.Store, 0, len(p.stores))
	for _, w := range p.stores {
		if s := w.Value(); s != nil {
			out = append(out, s)
		}
	}

	return out
}

func (p *storePruner) compactLocked() {
	kept := p.stores[:0]

	for _, w := range p.stores {
		if w.Value() != nil {
			kept = append(kept, w)
		}
	}

	clear(p.stores[len(kept):])
	p.stores = kept
}

// tracked is how many stores the pruner remembers (tests).
func (p *storePruner) tracked() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.stores)
}

func everyInBackground(d time.Duration, fn func()) {
	go func() {
		for range time.Tick(d) {
			fn()
		}
	}()
}
