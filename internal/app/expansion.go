package app

import (
	"cmp"
	"slices"
)

// expansion remembers which explorer containers are expanded, by key
// (ObjectInfo.FullID), so expansion survives relaunches, project list
// changes and refreshes, which all replace node IDs.
type expansion struct {
	open    map[string]int  // key → depth (1 project, 2 dataset, 3 shard group)
	pending map[string]bool // keys to expand once their parent loads
}

func (x *expansion) init() {
	if x.open == nil {
		x.open, x.pending = map[string]int{}, map[string]bool{}
	}
}

// SetExpanded records that a container was expanded or collapsed.
func (e *Explorer) SetExpanded(id uint64, open bool) {
	o, ok := e.info[id]
	if !ok || !o.Kind.Container() {
		return
	}

	e.exp.init()

	key := o.FullID()
	if !open {
		delete(e.exp.open, key)

		return
	}

	if _, known := e.exp.open[key]; !known && len(e.exp.open) >= maxExpanded {
		return
	}

	e.exp.open[key] = e.depth(id)
}

// ResetExpansion forgets the recorded and pending expansion.
func (e *Explorer) ResetExpansion() { e.exp = expansion{} }

func (e *Explorer) depth(id uint64) int {
	d := 0
	for n, ok := e.tree.Node(id); ok && n.ID != RootID; n, ok = e.tree.Node(n.Parent) {
		d++
	}

	return d
}

// ExpandedKeys returns the expanded containers' keys, parents first.
func (e *Explorer) ExpandedKeys() []string {
	keys := make([]string, 0, len(e.exp.open))
	for k := range e.exp.open {
		keys = append(keys, k)
	}

	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(e.exp.open[a], e.exp.open[b]), cmp.Compare(a, b))
	})

	return keys
}

// RestoreExpanded asks for containers to be expanded as their parents
// load (keys from ExpandedKeys, parents first). The UI expands the IDs
// that PendingExpansions returns.
func (e *Explorer) RestoreExpanded(keys []string) {
	e.exp.init()

	for i, k := range keys {
		if i >= maxExpanded {
			break
		}

		e.exp.pending[k] = true
	}
}

// PendingExpansions returns the children of id that are waiting to be
// expanded, and stops waiting for them.
func (e *Explorer) PendingExpansions(id uint64) []uint64 {
	if len(e.exp.pending) == 0 {
		return nil
	}

	var out []uint64

	for _, k := range e.Children(id) {
		o := e.info[k]
		if key := o.FullID(); o.Kind.Container() && e.exp.pending[key] {
			delete(e.exp.pending, key)
			out = append(out, k)
		}
	}

	return out
}

// ReopenExpanded returns the visible containers the user had expanded
// (recorded keys), parents first, for the UI to expand again after a
// filter cleared. Recorded keys under a project or dataset that has not
// loaded are marked pending, to open as it loads. The walk descends only
// into recorded containers, at most maxExpanded of them: containers
// expanded past that cap were never recorded and come back collapsed, as
// after a relaunch.
func (e *Explorer) ReopenExpanded() []uint64 {
	if len(e.exp.open) == 0 {
		return nil
	}

	e.exp.init()

	return e.reopenUnder(RootID, nil)
}

// reopenUnder appends id's visible children whose keys are recorded open,
// and theirs, to out (ReopenExpanded).
func (e *Explorer) reopenUnder(id uint64, out []uint64) []uint64 {
	for _, k := range e.Children(id) {
		o := e.info[k]
		if _, open := e.exp.open[o.FullID()]; !open || !o.Kind.Container() {
			continue
		}

		out = append(out, k)

		if (o.Kind == KindProject || o.Kind == KindDataset) && !e.Loaded(k) {
			e.reexpandUnder(o.FullID())

			continue
		}

		out = e.reopenUnder(k, out)
	}

	return out
}

// keepExpansion drops recorded keys of projects no longer listed and asks
// for the rest to be expanded again (the project nodes are new).
func (e *Explorer) keepExpansion(projects []string) {
	e.exp.init()

	for k := range e.exp.open {
		if !slices.ContainsFunc(projects, func(p string) bool { return isUnder(k, p) }) {
			delete(e.exp.open, k)
		}
	}

	for k := range e.exp.open {
		e.exp.pending[k] = true
	}
}

// reexpandUnder asks for the expanded containers under key to be expanded
// again after a refresh.
func (e *Explorer) reexpandUnder(key string) {
	for k := range e.exp.open {
		if k != key && isUnder(k, key) {
			e.exp.pending[k] = true
		}
	}
}

// isUnder reports whether key is prefix or a descendant of it.
func isUnder(key, prefix string) bool {
	return key == prefix || len(key) > len(prefix) && key[:len(prefix)] == prefix && key[len(prefix)] == '.'
}
