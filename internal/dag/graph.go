// Package dag lays out a directed graph in layers, with nested groups:
// each expanded group is laid out on its own first, and its parent places
// it as one node of the resulting size. Layering and ordering never look
// at geometry, so one ordering serves both directions and every interface
// size; a final pass maps layers and orders to x and y. The package knows
// nothing about plans or lineage.
package dag

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Caps. Input past a cap is cut, not refused: NewGraph keeps what fits
// and Graph.Dropped reports the cut so the caller can name the limit.
const (
	MaxNodes = 2000 // nodes kept, in input order
	MaxEdges = 4000 // edges kept, in input order, after self-loops and nested edges are dropped
	// MaxDepth is the deepest nesting kept: a node deeper than MaxDepth
	// (top-level nodes have depth 1) becomes a sibling of its ancestor at
	// depth MaxDepth.
	MaxDepth = 16
)

// Flags mark a group's layout rule.
type Flags uint8

// Lanes lays a group's members out as lanes: one layer, in input order,
// abutting along the order axis, each stretched to the deepest lane along
// the layer axis. Edges between lanes do not affect their placement.
const Lanes Flags = 1 << iota

// Tight places a member with no predecessors in its level and at least one
// successor one layer before its earliest successor instead of
// in the first layer, so a source that feeds a deep member sits right
// above it. Other members' layers and the number of layers stay as they
// are.
const Tight Flags = 1 << 1

// Node is one input node. A node is a group when another node names it
// as Parent.
type Node struct {
	// Parent is the enclosing group's index, or -1 at the top level. It
	// must be smaller than the node's own index (groups come first).
	Parent int32
	// Key is the node's identity across rebuilds; it enters the layout
	// cache's keys. Zero is allowed.
	Key   uint64
	Flags Flags
}

// Edge runs From → To, both node indices. Edges may join nodes at any
// depth, groups included; an edge between a group and its own member is
// dropped (Dropped.Nested), as is a self-loop (Dropped.Loops). Duplicate
// edges merge into one Route.
type Edge struct{ From, To int32 }

// Dropped counts what NewGraph cut or ignored.
type Dropped struct {
	Nodes  int // nodes past MaxNodes, with their members
	Cut    int // edges with an end among the nodes cut at MaxNodes
	Edges  int // edges past MaxEdges
	Deep   int // nodes moved up to depth MaxDepth
	Loops  int // self-loops
	Nested int // edges between a group and its own member
}

// Any reports whether anything was cut or ignored.
func (d Dropped) Any() bool { return d != Dropped{} }

// String names each limit that cut input, such as
// "3 nodes over the 2,000-node limit, 2 edges to nodes past it". Empty
// when nothing was cut.
func (d Dropped) String() string {
	var parts []string

	add := func(n int, one, many string) {
		switch {
		case n == 1:
			parts = append(parts, "1 "+one)
		case n > 1:
			parts = append(parts, thousands(n)+" "+many)
		}
	}

	add(d.Nodes, "node over the "+thousands(MaxNodes)+"-node limit", "nodes over the "+thousands(MaxNodes)+"-node limit")
	add(d.Cut, "edge to nodes past it", "edges to nodes past it")
	add(d.Edges, "edge over the "+thousands(MaxEdges)+"-edge limit", "edges over the "+thousands(MaxEdges)+"-edge limit")
	add(d.Deep, "node nested deeper than "+strconv.Itoa(MaxDepth)+" levels", "nodes nested deeper than "+strconv.Itoa(MaxDepth)+" levels")
	add(d.Loops, "self-loop", "self-loops")
	add(d.Nested, "edge between a group and its own member", "edges between a group and their own members")

	return strings.Join(parts, ", ")
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}

// Errors of NewGraph and Graph.Layout. Invalid input is a programming
// error and fails; input past a cap is cut and reported in Dropped.
var (
	ErrBadParent = errors.New("dag: parent index not before the node")
	ErrBadEdge   = errors.New("dag: edge end out of range")
	ErrInput     = errors.New("dag: input slice shorter than the graph")
)

// Graph is an immutable, validated graph with its nesting and the edges
// lifted to each level precomputed. Safe for concurrent use.
//
// A level is the set of direct members of one group, or of the top level,
// which uses the virtual slot n. Per-slot arrays have n+1 entries (n+2 for
// offsets).
type Graph struct {
	n      int32
	parent []int32 // n; -1 at the top
	depth  []uint8 // n; top-level nodes have depth 1
	key    []uint64
	flags  []Flags
	group  []bool // has members

	kidOff []int32 // n+2; members of slot s are kids[kidOff[s]:kidOff[s+1]]
	kids   []int32 // ascending index within each slot
	local  []int32 // position of node i among its parent's members

	// Kept edges, input order.
	from, to []int32
	orig     []int32 // index in the input edge slice
	lvlU     []int32 // member of the level holding the edge that contains from
	lvlV     []int32 // the same for to

	lvlOff []int32  // n+2; level edges of slot s are lvl[2*lvlOff[s] : 2*lvlOff[s+1]]
	lvl    []int32  // pairs (u, v) in local member indices, deduplicated, first occurrence order
	hash   []uint64 // n+1; each slot's topology hash, for Cache keys

	maxK, maxE int // largest level, in members and in level edges
	dropped    Dropped
}

// NewGraph validates and indexes nodes and edges, applying the caps.
// It copies what it keeps; the caller may reuse the slices.
func NewGraph(nodes []Node, edges []Edge) (*Graph, error) {
	n := min(len(nodes), MaxNodes)

	for i := range n {
		if p := nodes[i].Parent; p < -1 || int(p) >= i {
			return nil, fmt.Errorf("%w: node %d has parent %d", ErrBadParent, i, p)
		}
	}

	for i, e := range edges {
		if e.From < 0 || int(e.From) >= len(nodes) || e.To < 0 || int(e.To) >= len(nodes) {
			return nil, fmt.Errorf("%w: edge %d is %d→%d with %d nodes", ErrBadEdge, i, e.From, e.To, len(nodes))
		}
	}

	g := &Graph{n: i32(n)}
	g.dropped.Nodes = len(nodes) - n
	g.nest(nodes[:n])
	g.members()
	g.lift(edges)
	g.groupEdges()
	g.hashLevels()

	return g, nil
}

// nest copies parents, keys and flags and caps the depth.
func (g *Graph) nest(nodes []Node) {
	n := len(nodes)
	g.parent = make([]int32, n)
	g.depth = make([]uint8, n)
	g.key = make([]uint64, n)
	g.flags = make([]Flags, n)
	g.group = make([]bool, n)

	for i, nd := range nodes {
		p, d := nd.Parent, 1
		if p >= 0 {
			d = int(g.depth[p]) + 1
		}

		if d > MaxDepth { // the parent sits at MaxDepth: join its parent
			p, d = g.parent[p], MaxDepth
			g.dropped.Deep++
		}

		g.parent[i], g.depth[i] = p, uint8(d)
		g.key[i], g.flags[i] = nd.Key, nd.Flags

		if p >= 0 {
			g.group[p] = true
		}
	}
}

// slot is the level slot of a parent index: the parent, or n at the top.
func (g *Graph) slot(parent int32) int32 {
	if parent < 0 {
		return g.n
	}

	return parent
}

// members builds the members CSR by a stable counting sort on the slot.
func (g *Graph) members() {
	n := int(g.n)
	g.kidOff = make([]int32, n+2)
	g.kids = make([]int32, n)
	g.local = make([]int32, n)

	for i := range n {
		g.kidOff[g.slot(g.parent[i])+1]++
	}

	for s := range n + 1 {
		g.kidOff[s+1] += g.kidOff[s]
		g.maxK = max(g.maxK, int(g.kidOff[s+1]-g.kidOff[s]))
	}

	fill := make([]int32, n+1)
	for i := range n {
		s := g.slot(g.parent[i])
		g.local[i] = fill[s]
		g.kids[g.kidOff[s]+fill[s]] = i32(i)
		fill[s]++
	}
}

// lift keeps the edges that fit and records, for each, the two members of
// the innermost level that holds both ends.
func (g *Graph) lift(edges []Edge) {
	for i, e := range edges {
		switch {
		case e.From >= g.n || e.To >= g.n:
			g.dropped.Cut++

			continue
		case e.From == e.To:
			g.dropped.Loops++

			continue
		}

		u, v := g.common(e.From, e.To)
		if u == v {
			g.dropped.Nested++

			continue
		}

		if len(g.from) == MaxEdges {
			g.dropped.Edges++

			continue
		}

		g.from, g.to = append(g.from, e.From), append(g.to, e.To)
		g.orig = append(g.orig, i32(i))
		g.lvlU, g.lvlV = append(g.lvlU, u), append(g.lvlV, v)
	}
}

// common climbs a and b to the children of their nearest common ancestor
// (or of the top level). It returns equal nodes when one end contains the
// other.
func (g *Graph) common(a, b int32) (u, v int32) {
	u, v = a, b

	for g.depth[u] > g.depth[v] {
		u = g.parent[u]
	}

	for g.depth[v] > g.depth[u] {
		v = g.parent[v]
	}

	for u != v && g.parent[u] != g.parent[v] {
		u, v = g.parent[u], g.parent[v]
	}

	return u, v
}

// groupEdges groups the lifted edges by level, as local pairs, merging
// duplicates and keeping the first occurrence's order.
func (g *Graph) groupEdges() {
	n := int(g.n)
	g.lvlOff = make([]int32, n+2)

	seen := make(map[uint64]struct{}, len(g.lvlU))
	keep := make([]bool, len(g.lvlU))

	for e, u := range g.lvlU {
		s, lu, lv := g.slot(g.parent[u]), g.local[u], g.local[g.lvlV[e]]

		k := uint64(s)<<42 | uint64(lu)<<21 | uint64(lv) //nolint:gosec // s, lu, lv are in [0, MaxNodes]
		if _, dup := seen[k]; dup {
			continue
		}

		seen[k], keep[e] = struct{}{}, true
		g.lvlOff[s+1]++
	}

	for s := range n + 1 {
		g.lvlOff[s+1] += g.lvlOff[s]
		g.maxE = max(g.maxE, int(g.lvlOff[s+1]-g.lvlOff[s]))
	}

	g.lvl = make([]int32, 2*g.lvlOff[n+1])
	fill := make([]int32, n+1)

	for e, u := range g.lvlU {
		if !keep[e] {
			continue
		}

		s := g.slot(g.parent[u])
		at := 2 * (g.lvlOff[s] + fill[s])
		g.lvl[at], g.lvl[at+1] = g.local[u], g.local[g.lvlV[e]]
		fill[s]++
	}
}

// Len is the number of nodes kept (at most MaxNodes).
func (g *Graph) Len() int { return int(g.n) }

// Dropped reports what NewGraph cut or ignored.
func (g *Graph) Dropped() Dropped { return g.dropped }

// Parent is node i's enclosing group after depth capping, or -1.
func (g *Graph) Parent(i int32) int32 { return g.parent[i] }

// IsGroup reports whether node i has members.
func (g *Graph) IsGroup(i int32) bool { return g.group[i] }

// kidsOf returns the members of slot s.
func (g *Graph) kidsOf(s int32) []int32 { return g.kids[g.kidOff[s]:g.kidOff[s+1]] }

// edgesOf returns the level edges of slot s as local pairs.
func (g *Graph) edgesOf(s int32) []int32 { return g.lvl[2*g.lvlOff[s] : 2*g.lvlOff[s+1]] }

// i32 narrows an index or count that the caps bound (MaxNodes, MaxEdges)
// or that indexes an input slice already validated against them.
func i32(v int) int32 {
	return int32(v) //nolint:gosec // bounded by MaxNodes, MaxEdges or a slice length
}
