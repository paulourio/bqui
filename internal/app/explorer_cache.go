package app

// explorerCache memoizes what the outline asks for repeatedly: NSOutlineView
// queries a parent's children once per index, so recomputing the visible
// list on each call made enumeration quadratic.
//
// It is valid for one tree generation and one filter: view() drops it when
// the tree changes, and refilter() when the filter or starred set changes.
// Like the rest of Explorer it is used on the UI thread only.
type explorerCache struct {
	gen  uint64              // tree generation it was built for
	kids map[uint64][]uint64 // visible children per parent
}

// view returns the cache, reset if the tree changed since it was built.
func (e *Explorer) view() *explorerCache {
	if g := e.tree.generation(); e.cache.kids == nil || e.cache.gen != g {
		e.cache = explorerCache{gen: g, kids: make(map[uint64][]uint64)}
	}

	return &e.cache
}
