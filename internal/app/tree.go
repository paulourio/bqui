// Package app holds bqui's UI-agnostic state and view models. Nothing here
// imports AppKit, so it is fully testable on Linux.
package app

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// NodeKind classifies explorer tree nodes.
type NodeKind int

// Explorer node kinds.
const (
	KindRoot NodeKind = iota
	KindSection
	KindProject
	KindDataset
	KindTable
	KindView
	KindMaterializedView
	KindExternalTable
	KindSnapshot
	KindRoutine
	KindModel
	KindPlaceholder // "Loading…", errors, empty markers
	KindShardGroup  // date-sharded tables (events_20240101, ...) shown as one node
)

var kindNames = [...]string{
	KindRoot:             "root",
	KindSection:          "section",
	KindProject:          "project",
	KindDataset:          "dataset",
	KindTable:            "table",
	KindView:             "view",
	KindMaterializedView: "materialized view",
	KindExternalTable:    "external table",
	KindSnapshot:         "snapshot",
	KindRoutine:          "routine",
	KindModel:            "model",
	KindPlaceholder:      "placeholder",
	KindShardGroup:       "sharded table",
}

func (k NodeKind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}

	return "unknown"
}

// Container reports whether nodes of this kind can have children.
func (k NodeKind) Container() bool {
	switch k {
	case KindRoot, KindSection, KindProject, KindDataset, KindShardGroup:
		return true
	case KindTable, KindView, KindMaterializedView, KindExternalTable,
		KindSnapshot, KindRoutine, KindModel, KindPlaceholder:
	}

	return false
}

// RootID is the handle of the invisible tree root.
const RootID uint64 = 0

// Node is one explorer tree entry. Values returned by Tree are copies.
type Node struct {
	ID       uint64
	Parent   uint64
	Kind     NodeKind
	Title    string
	Detail   string // tooltip / secondary text
	Children []uint64

	lower string // Title folded to lower case, for filtering
}

// Tree is a concurrency-safe tree with stable, small integer handles, suitable
// for backing an outline view.
type Tree struct {
	mu    sync.RWMutex
	nodes map[uint64]*Node
	next  uint64
	// version changes on every mutation, so views derived from the tree
	// can tell when they are stale.
	version atomic.Uint64
}

// NewTree returns an empty tree containing only the root.
func NewTree() *Tree {
	return &Tree{
		nodes: map[uint64]*Node{RootID: {ID: RootID, Kind: KindRoot}},
		next:  RootID + 1,
	}
}

// Add appends a child under parent and returns its handle. It returns 0 if
// parent does not exist.
func (t *Tree) Add(parent uint64, kind NodeKind, title, detail string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()

	p, ok := t.nodes[parent]
	if !ok {
		return 0
	}

	id := t.next
	t.next++
	t.nodes[id] = &Node{ID: id, Parent: parent, Kind: kind, Title: title, Detail: detail, lower: strings.ToLower(title)}
	p.Children = append(p.Children, id)
	t.version.Add(1)

	return id
}

// Clear removes all descendants of id, keeping id itself.
func (t *Tree) Clear(id uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	n, ok := t.nodes[id]
	if !ok {
		return
	}

	for _, c := range n.Children {
		t.removeLocked(c)
	}

	n.Children = nil
	t.version.Add(1)
}

// Remove deletes id and its descendants (never the root).
func (t *Tree) Remove(id uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	n, ok := t.nodes[id]
	if !ok || id == RootID {
		return
	}

	if p, ok := t.nodes[n.Parent]; ok {
		p.Children = slices.DeleteFunc(p.Children, func(c uint64) bool { return c == id })
	}

	t.removeLocked(id)
	t.version.Add(1)
}

func (t *Tree) removeLocked(id uint64) {
	n, ok := t.nodes[id]
	if !ok {
		return
	}

	for _, c := range n.Children {
		t.removeLocked(c)
	}

	delete(t.nodes, id)
}

// Node returns a copy of the node with handle id.
func (t *Tree) Node(id uint64) (Node, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	n, ok := t.nodes[id]
	if !ok {
		return Node{}, false
	}

	cp := *n
	cp.Children = append([]uint64(nil), n.Children...)

	return cp, true
}

// Children returns the child handles of id.
func (t *Tree) Children(id uint64) []uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()

	n, ok := t.nodes[id]
	if !ok {
		return nil
	}

	return append([]uint64(nil), n.Children...)
}

// SetTitle changes a node's title and detail.
func (t *Tree) SetTitle(id uint64, title, detail string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if n, ok := t.nodes[id]; ok {
		n.Title, n.Detail, n.lower = title, detail, strings.ToLower(title)
		t.version.Add(1)
	}
}

// generation identifies the tree's current contents: it differs after any
// Add, Clear or SetTitle.
func (t *Tree) generation() uint64 { return t.version.Load() }

// Path returns the titles from the top-level ancestor down to id.
func (t *Tree) Path(id uint64) []string {
	t.mu.RLock()
	defer t.mu.RUnlock()

	var path []string

	for n, ok := t.nodes[id]; ok && n.ID != RootID; n, ok = t.nodes[n.Parent] {
		path = append([]string{n.Title}, path...)
	}

	return path
}

// Len returns the number of nodes, excluding the root.
func (t *Tree) Len() int {
	t.mu.RLock()
	defer t.mu.RUnlock()

	return len(t.nodes) - 1
}

// textVisible returns the nodes the text filter q (lower case) shows: those
// whose title contains q, their ancestors, and the descendants of matching
// containers. Placeholders never match. It walks the tree once under one
// read lock.
func (t *Tree) textVisible(q string) map[uint64]bool {
	t.mu.RLock()
	defer t.mu.RUnlock()

	vis := make(map[uint64]bool)

	var walk func(n *Node, ancestorMatch bool) bool

	walk = func(n *Node, ancestorMatch bool) bool {
		match := n.Kind != KindPlaceholder && strings.Contains(n.lower, q)
		childVisible := false

		for _, k := range n.Children {
			if c, ok := t.nodes[k]; ok && walk(c, ancestorMatch || match) {
				childVisible = true
			}
		}

		visible := match || ancestorMatch || childVisible
		if visible {
			vis[n.ID] = true
		}

		return visible
	}

	walk(t.nodes[RootID], false)

	return vis
}
