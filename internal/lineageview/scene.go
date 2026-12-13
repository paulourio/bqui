package lineageview

import (
	"math"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// Scene is one built lineage graph mapped to a layout graph. The layout
// graph's elements are the frames and lanes first, in lineage frame order,
// then the kept nodes in lineage node order, so every parent comes before
// its members. It is immutable and safe to share between goroutines.
type Scene struct {
	G lineage.Graph
	D *dag.Graph
	// Depth is each element's nesting depth, 1 at the top level.
	Depth []uint8
	// Frames is how many elements are frames or lanes.
	Frames int
	Built  time.Time
	Gen    uint64
	// Odd counts laned frames that hold something other than lanes; they
	// are laid out as plain frames.
	Odd int
	// Folded counts the boxes whose members were left out so the layout
	// input fits dag.MaxNodes; those boxes stay collapsed.
	Folded int

	node  []int32 // element → lineage node, -1 for a frame
	elem  []int32 // lineage node → element, its box's for a folded member, -1 when cut
	lane  []int32 // element → the innermost lane holding it, -1 for none
	index map[uint64]int32
	names [numNames][]string // per detail, lineage node → shown table name, "" for other nodes
}

// NewScene maps g to a layout graph. Frames and lanes count toward
// dag.MaxNodes with the nodes: when they do not all fit, the members of
// the last boxes are left out first (the boxes stay collapsed), and if
// that is not enough the layout cuts the last nodes and reports it in
// D.Dropped(). project completes two-part table names in NameFull; ""
// leaves them as written.
func NewScene(g lineage.Graph, built time.Time, gen uint64, project string) (*Scene, error) {
	nf, nn := len(g.Frames), len(g.Nodes)
	sc := &Scene{G: g, Built: built, Gen: gen, Frames: nf, elem: make([]int32, nn)}
	sc.names = tableNames(&sc.G, project)

	fold := foldBoxes(g, nf+nn-dag.MaxNodes)

	nodes := make([]dag.Node, 0, min(nf+nn, dag.MaxNodes+nn))
	sc.node = make([]int32, 0, cap(nodes))

	flags := sc.frameFlags(g)

	for i := range g.Frames {
		f := &g.Frames[i]
		nodes = append(nodes, dag.Node{Parent: f.Parent, Key: f.Key, Flags: flags[i]})
		sc.node = append(sc.node, -1)
	}

	nodes = sc.addNodes(g, fold, nodes)

	for _, f := range fold {
		if f {
			sc.Folded++
		}
	}

	// Depth stops at dag.MaxDepth, as the layout's does, so PaintList and
	// dag.Layout.Hit break ties alike past it.
	sc.Depth = make([]uint8, len(nodes))
	for i, n := range nodes {
		sc.Depth[i] = 1
		if n.Parent >= 0 {
			sc.Depth[i] = min(sc.Depth[n.Parent]+1, dag.MaxDepth)
		}
	}

	edges := sc.edges(g, nodes)

	d, err := dag.NewGraph(nodes, edges)
	if err != nil {
		return nil, err
	}

	sc.D = d

	// Elements the layout cut are not drawn: forget them.
	if kept := d.Len(); kept < len(nodes) {
		for i, e := range sc.elem {
			if e >= n32(kept) {
				sc.elem[i] = -1
			}
		}

		sc.node, sc.Depth = sc.node[:kept], sc.Depth[:kept]
	}

	sc.lane = sc.lanes()

	sc.index = make(map[uint64]int32, len(sc.node))
	for i := range n32(len(sc.node)) {
		if _, ok := sc.index[sc.Key(i)]; !ok {
			sc.index[sc.Key(i)] = i
		}
	}

	return sc, nil
}

// addNodes appends g's nodes to nodes, leaving out the members of
// folded boxes, and maps each node to its element.
func (sc *Scene) addNodes(g lineage.Graph, fold []bool, nodes []dag.Node) []dag.Node {
	for i := range g.Nodes {
		n := &g.Nodes[i]

		if n.Parent >= 0 && fold[n.Parent] {
			sc.elem[i] = sc.elem[n.Parent]

			continue
		}

		parent := int32(-1)

		switch {
		case n.Parent >= 0:
			parent = sc.elem[n.Parent]
		case n.Frame >= 0:
			parent = n.Frame
		}

		sc.elem[i] = n32(len(nodes))
		nodes = append(nodes, dag.Node{Parent: parent, Key: n.Key})
		sc.node = append(sc.node, int32(i))
	}

	return nodes
}

// foldBoxes picks the boxes whose members are left out so that excess
// fewer elements remain, the last boxes first.
func foldBoxes(g lineage.Graph, excess int) []bool {
	fold := make([]bool, len(g.Nodes))
	if excess <= 0 {
		return fold
	}

	members := make([]int, len(g.Nodes))
	for _, n := range g.Nodes {
		if n.Parent >= 0 {
			members[n.Parent]++
		}
	}

	for i := len(g.Nodes) - 1; i >= 0 && excess > 0; i-- {
		if members[i] > 0 {
			fold[i] = true
			excess -= members[i]
		}
	}

	return fold
}

// frameFlags gives each laned frame the Lanes rule when all its members
// are lanes, and counts the ones that are not in Odd.
func (sc *Scene) frameFlags(g lineage.Graph) []dag.Flags {
	flags := make([]dag.Flags, len(g.Frames))
	plain := make([]bool, len(g.Frames)) // holds a non-lane member

	for _, f := range g.Frames {
		if f.Parent >= 0 && f.Kind != lineage.FrameLane {
			plain[f.Parent] = true
		}
	}

	for _, n := range g.Nodes {
		if n.Parent < 0 && n.Frame >= 0 {
			plain[n.Frame] = true
		}
	}

	for i, f := range g.Frames {
		switch f.Kind {
		case lineage.FrameIf, lineage.FrameCase, lineage.FrameException:
			if plain[i] {
				sc.Odd++
			} else {
				flags[i] = dag.Lanes
			}
		default: // loops and lanes lay out as plain groups
		}
	}

	return flags
}

// edges maps the lineage edges to elements, skipping the ones a folded
// box turns into self-loops or edges to its own member.
func (sc *Scene) edges(g lineage.Graph, nodes []dag.Node) []dag.Edge {
	out := make([]dag.Edge, 0, len(g.Adj))

	inside := func(a, b int32) bool { // a is b or holds it
		for ; b >= 0; b = nodes[b].Parent {
			if a == b {
				return true
			}
		}

		return false
	}

	for i := range g.Nodes {
		from := sc.elem[i]

		for _, j := range g.Edges(i) {
			to := sc.elem[j]
			if inside(from, to) || inside(to, from) {
				continue
			}

			out = append(out, dag.Edge{From: from, To: to})
		}
	}

	return out
}

// n32 converts a count to int32; every count here is bounded far below
// the int32 range by dag.MaxNodes.
func n32(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}

	return int32(n) //nolint:gosec // G115: checked above
}

// Len is the number of elements.
func (sc *Scene) Len() int { return len(sc.node) }

// Elem splits element i into a frame index or a node index; the other
// is -1.
func (sc *Scene) Elem(i int32) (frame, node int) {
	if n := sc.node[i]; n >= 0 {
		return -1, int(n)
	}

	return int(i), -1
}

// ElemOf is lineage node n's element: its own, its folded box's, or -1
// when the layout cut it.
func (sc *Scene) ElemOf(n int) int32 { return sc.elem[n] }

// Key is element i's stable key.
func (sc *Scene) Key(i int32) uint64 {
	f, n := sc.Elem(i)
	if n >= 0 {
		return sc.G.Nodes[n].Key
	}

	return sc.G.Frames[f].Key
}

// Index is the element with key, or -1. When keys collide, the first
// element wins.
func (sc *Scene) Index(key uint64) int32 {
	if i, ok := sc.index[key]; ok {
		return i
	}

	return -1
}

// Pos is element i's editor position; false when it has none.
func (sc *Scene) Pos(i int32) (lineage.Pos, bool) {
	var p lineage.Pos

	if f, n := sc.Elem(i); n >= 0 {
		p = lineage.Pos{Line: sc.G.Nodes[n].Line, Column: sc.G.Nodes[n].Column}
	} else {
		p = lineage.Pos{Line: sc.G.Frames[f].Line, Column: sc.G.Frames[f].Column}
	}

	return p, p.Line > 0
}

// Title is element i's label as drawn, a table's name in detail nm.
func (sc *Scene) Title(i int32, nm Names) string {
	f, n := sc.Elem(i)
	if n < 0 {
		return sc.G.FrameTitle(f)
	}

	if name := sc.tableName(n, nm); name != "" {
		return sc.G.TitleAs(n, name)
	}

	return sc.G.Title(n)
}

// tableName is lineage node n's table name in detail nm, or a box's
// label naming its table so; "" for other nodes.
func (sc *Scene) tableName(n int, nm Names) string {
	if nm < numNames && n < len(sc.names[nm]) {
		return sc.names[nm][n]
	}

	return ""
}

// FullName is element i's name in full: a table's full ID (the project
// filled in), a box's label with the written table's full ID, else the
// node's own name; "" for a frame.
func (sc *Scene) FullName(i int32) string {
	_, n := sc.Elem(i)
	if n < 0 {
		return ""
	}

	if name := sc.tableName(n, NameFull); name != "" {
		return name
	}

	return sc.str(sc.G.Nodes[n].Name)
}

// Tooltip is element i's full label, uncut (a table's full ID), what a
// variable is, and for a ↻ box what it reads from the loop's previous
// iteration.
func (sc *Scene) Tooltip(i int32) string {
	f, n := sc.Elem(i)
	if n < 0 {
		fr := &sc.G.Frames[f]
		s := sc.str(fr.Label)

		if t := sc.str(fr.Text); t != "" {
			s += " " + t
		}

		return s
	}

	s := sc.FullName(i)
	if title := sc.Title(i, NameFull); !strings.HasSuffix(title, "…") {
		s = title
	}

	if node := &sc.G.Nodes[n]; node.Kind == lineage.KindVar {
		scope := "Script variable "
		if node.Flags&lineage.FlagBlock != 0 {
			scope = "Block variable (BEGIN … END) "
		}

		s = scope + s
	}

	var loops []string

	for _, lr := range sc.G.LoopReads {
		if int(lr.Box) == n {
			loops = append(loops, sc.str(lr.Name))
		}
	}

	if len(loops) > 0 {
		s += "\nReads " + strings.Join(loops, ", ") + " from the previous iteration"
	}

	return s
}

func (sc *Scene) str(i uint32) string {
	if int(i) < len(sc.G.Strings) {
		return sc.G.Strings[i]
	}

	return ""
}

// IsFrame reports whether element i is a frame or a lane.
func (sc *Scene) IsFrame(i int32) bool { return sc.node[i] < 0 }

// IsLane reports whether element i is a lane.
func (sc *Scene) IsLane(i int32) bool {
	f, _ := sc.Elem(i)

	return f >= 0 && sc.G.Frames[f].Kind == lineage.FrameLane
}

// Node is element i's lineage node, nil for a frame.
func (sc *Scene) Node(i int32) *lineage.Node {
	if n := sc.node[i]; n >= 0 {
		return &sc.G.Nodes[n]
	}

	return nil
}

// IsBox reports whether element i is a statement box that can expand.
func (sc *Scene) IsBox(i int32) bool { return sc.node[i] >= 0 && sc.D.IsGroup(i) }
