package app

// explorerCache memoizes what the outline asks for repeatedly: NSOutlineView
// queries a parent's children once per index, so recomputing the visible
// list on each call made enumeration quadratic.
//
// It is valid for one tree generation and one filter: view() drops it when
// the tree changes, and refilter() when the filter or starred set changes.
// Like the rest of Explorer it is used on the UI thread only.
type explorerCache struct {
	gen  uint64               // tree generation it was built for
	kids map[uint64][]uint64  // visible children per parent
	refs map[objectKey]uint64 // Find index, built on first Find
}

// objectKey is what Find looks up: project[.dataset[.name]].
type objectKey struct{ project, dataset, name string }

// view returns the cache, reset if the tree changed since it was built.
func (e *Explorer) view() *explorerCache {
	if g := e.tree.generation(); e.cache.kids == nil || e.cache.gen != g {
		e.cache = explorerCache{gen: g, kids: make(map[uint64][]uint64)}
	}

	return &e.cache
}

// buildRefs indexes every object in the tree, filtered out or not, walking
// the raw tree in pre-order so the first node wins on duplicate keys. Info
// entries whose nodes left the tree are not indexed.
func (e *Explorer) buildRefs() map[objectKey]uint64 {
	refs := make(map[objectKey]uint64, len(e.info))

	var walk func(id uint64)

	walk = func(id uint64) {
		for _, k := range e.tree.Children(id) {
			if o, ok := e.info[k]; ok {
				key := objectKey{o.Project, o.Dataset, o.Name}
				if _, dup := refs[key]; !dup {
					refs[key] = k
				}
			}

			walk(k)
		}
	}

	walk(RootID)

	return refs
}
