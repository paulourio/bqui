package dag

import (
	"errors"
	"strings"
	"testing"
)

func TestNewGraphErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		nodes []Node
		edges []Edge
		want  error
		index string
	}{
		{"parent is the node", []Node{{Parent: -1}, {Parent: 1}}, nil, ErrBadParent, "node 1"},
		{"parent after the node", []Node{{Parent: 1}, {Parent: -1}}, nil, ErrBadParent, "node 0"},
		{"parent below -1", []Node{{Parent: -1}, {Parent: -2}}, nil, ErrBadParent, "node 1"},
		{"edge past the end", []Node{{Parent: -1}}, []Edge{{0, 0}, {0, 1}}, ErrBadEdge, "edge 1"},
		{"negative edge end", []Node{{Parent: -1}}, []Edge{{-1, 0}}, ErrBadEdge, "edge 0"},
	}

	for _, c := range cases {
		_, err := NewGraph(c.nodes, c.edges)
		if !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.index) {
			t.Errorf("%s: error %v, want %v naming %q", c.name, err, c.want, c.index)
		}
	}
}

func TestNewGraphDrops(t *testing.T) {
	t.Parallel()

	// 0 is a group holding 1; 2 is top level.
	nodes := []Node{{Parent: -1}, {Parent: 0}, {Parent: -1}}
	edges := []Edge{{2, 2}, {0, 1}, {1, 0}, {1, 2}, {1, 2}}

	g := mustGraph(t, nodes, edges)
	d := g.Dropped()

	if d != (Dropped{Loops: 1, Nested: 2}) {
		t.Errorf("dropped %+v, want 1 loop and 2 nested", d)
	}

	if !g.IsGroup(0) || g.IsGroup(1) || g.Parent(1) != 0 || g.Parent(2) != -1 {
		t.Error("nesting misread")
	}

	l := mustLayout(t, g, uniform(3, TopToBottom))
	if len(l.Routes) != 1 || l.Routes[0].From != 1 || l.Routes[0].To != 2 || l.Routes[0].First != 3 || l.Routes[0].Count != 2 {
		t.Errorf("routes %+v, want one 1→2 standing for edges 3 and 4", l.Routes)
	}

	cases := []struct {
		d    Dropped
		want string
	}{
		{
			Dropped{Nodes: 1, Cut: 1, Edges: 1, Deep: 1, Loops: 1, Nested: 1},
			"1 node over the 2,000-node limit, 1 edge to nodes past it, 1 edge over the 4,000-edge limit, " +
				"1 node nested deeper than 16 levels, 1 self-loop, 1 edge between a group and its own member",
		},
		{
			Dropped{Nodes: 2, Cut: 3, Edges: 1200, Deep: 4, Loops: 5, Nested: 6},
			"2 nodes over the 2,000-node limit, 3 edges to nodes past it, 1,200 edges over the 4,000-edge limit, " +
				"4 nodes nested deeper than 16 levels, 5 self-loops, 6 edges between a group and their own members",
		},
	}

	for _, c := range cases {
		if got := c.d.String(); got != c.want {
			t.Errorf("Dropped%+v.String()\n got %q\nwant %q", c.d, got, c.want)
		}
	}

	if (Dropped{}).String() != "" || (Dropped{}).Any() || !(Dropped{Loops: 1}).Any() {
		t.Error("empty Dropped must print nothing and report no cut")
	}
}

func TestMaxNodes(t *testing.T) {
	t.Parallel()

	flat := func(n int) []Node {
		nodes := make([]Node, n)
		for i := range nodes {
			nodes[i].Parent = -1
		}

		return nodes
	}

	// The last node is a leaf over the cap with two edges.
	over := flat(MaxNodes + 1)
	g := mustGraph(t, over, []Edge{{0, MaxNodes}, {MaxNodes, 1}, {0, 1}})

	if g.Len() != MaxNodes || g.Dropped() != (Dropped{Nodes: 1, Cut: 2}) {
		t.Errorf("over: len %d dropped %+v", g.Len(), g.Dropped())
	}

	// Review finding 2: the edge limit was not reached, so the text must
	// not name it.
	if s, want := g.Dropped().String(), "1 node over the 2,000-node limit, 2 edges to nodes past it"; s != want {
		t.Errorf("over: Dropped.String() = %q, want %q", s, want)
	}

	// Node MaxNodes-1 is a group whose only member is cut: it becomes a leaf.
	over[MaxNodes].Parent = MaxNodes - 1
	g = mustGraph(t, over, nil)

	if g.Len() != MaxNodes || g.IsGroup(MaxNodes-1) || g.Dropped().Nodes != 1 {
		t.Errorf("group: len %d, group %v, dropped %+v", g.Len(), g.IsGroup(MaxNodes-1), g.Dropped())
	}

	g = mustGraph(t, flat(MaxNodes), []Edge{{0, MaxNodes - 1}})
	if g.Len() != MaxNodes || g.Dropped().Any() {
		t.Errorf("control: len %d dropped %+v", g.Len(), g.Dropped())
	}
}

func TestMaxEdges(t *testing.T) {
	t.Parallel()

	nodes := make([]Node, 100)
	for i := range nodes {
		nodes[i].Parent = -1
	}

	edges := make([]Edge, 0, MaxEdges+1)
	for a := range int32(100) {
		for b := a + 1; b < 100 && len(edges) < MaxEdges+1; b++ {
			edges = append(edges, Edge{a, b})
		}
	}

	g := mustGraph(t, nodes, edges)
	if len(g.from) != MaxEdges || g.Dropped() != (Dropped{Edges: 1}) {
		t.Fatalf("kept %d dropped %+v", len(g.from), g.Dropped())
	}

	l := mustLayout(t, g, uniform(100, TopToBottom))
	if last := l.Routes[len(l.Routes)-1]; len(l.Routes) != MaxEdges || last.First != MaxEdges-1 {
		t.Errorf("%d routes, last stands for edge %d: the last input edge must be the one cut", len(l.Routes), last.First)
	}

	g = mustGraph(t, nodes, edges[:MaxEdges])
	if len(g.from) != MaxEdges || g.Dropped().Any() {
		t.Errorf("control: kept %d dropped %+v", len(g.from), g.Dropped())
	}
}

// nestChain nests groups: node i is a member of node i-1, so node i has
// depth i+1.
func nestChain(n int) []Node {
	nodes := make([]Node, n)
	for i := range nodes {
		nodes[i].Parent = int32(i - 1)
	}

	return nodes
}

func TestMaxDepth(t *testing.T) {
	t.Parallel()

	// 17 groups plus a leaf: depths 1..18. Nodes 16 and 17 (depths 17 and
	// 18) become siblings of node 15, the ancestor at depth MaxDepth.
	g := mustGraph(t, nestChain(18), []Edge{{17, 0}})

	if g.Dropped().Deep != 2 || g.Parent(16) != 14 || g.Parent(17) != 14 || g.IsGroup(15) || g.IsGroup(16) {
		t.Errorf("deep %d, parents of 16 and 17: %d %d", g.Dropped().Deep, g.Parent(16), g.Parent(17))
	}

	for i := range int32(18) {
		if d := g.depth[i]; d > MaxDepth {
			t.Errorf("node %d at depth %d", i, d)
		}
	}

	if d := g.Dropped(); d.Nested != 1 {
		t.Errorf("edge from a member to its top group: dropped %+v", d)
	}

	mustLayout(t, g, uniform(18, LeftToRight))

	g = mustGraph(t, nestChain(MaxDepth), nil)
	if g.Dropped().Any() || g.Parent(MaxDepth-1) != MaxDepth-2 {
		t.Errorf("control: dropped %+v", g.Dropped())
	}
}
