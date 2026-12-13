package plan

import (
	"math"

	"github.com/paulourio/bqui/internal/dag"
)

// MaxScale is the largest scale LayoutAt draws at.
const MaxScale = 16.0

// Node geometry (points) at scale 1, the default interface size.
const (
	NodeWidth  = 190.0
	NodeHeight = 76.0 // title, detail, flag and call pill rows
	// TableHeight is a data source node's height (NodeWidth wide).
	TableHeight = 40.0
	HGap        = 36.0
	VGap        = 56.0
	Margin      = 24.0
)

// Point is a layout coordinate (origin top-left, y grows downward).
type Point struct{ X, Y float64 }

// Node is a laid-out stage or data source.
type Node struct {
	ID           int64 // a stage's ID, or TableID(k) for a data source
	Layer, Order int
	X, Y         float64 // top-left corner
	W, H         float64 // size at the layout's scale
	// Table is the index in Layout.Tables of a data source node, -1 for a
	// stage.
	Table int
	// Out reports whether an edge leaves the node.
	Out bool
}

// Edge connects an input stage or data source (From) to a consumer (To).
type Edge struct {
	From, To int64
	A, B     Point // bottom-center of From → top-center of To
}

// Layout is a layered drawing of the stage DAG, inputs on top.
type Layout struct {
	// Nodes holds stages by ID and data sources by TableID.
	Nodes         map[int64]*Node
	Edges         []Edge
	Width, Height float64
	Layers        [][]int64
	// NodeW and NodeH are every stage node's size at the layout's scale.
	NodeW, NodeH float64
	// Tables are the data sources drawn, one per stage and table it reads.
	Tables []TableNode
	// Dropped counts the stages left out past dag.MaxNodes, the last ones
	// listed; zero for every plan BigQuery has returned so far. They have
	// no entry in Nodes, so the view can say "Showing Stages() of
	// Stages()+Dropped stages".
	Dropped int
	// DroppedTables counts the data sources left out: past MaxTableNodes,
	// or past dag.MaxNodes (they come after every stage).
	DroppedTables int
	// DroppedInputs counts the stage inputs left out: those that read a
	// stage left out, and those past dag.MaxEdges.
	DroppedInputs int
	stages        int
}

// Stages counts the stage nodes laid out.
func (l Layout) Stages() int {
	if l.stages > 0 {
		return l.stages
	}

	return max(0, len(l.Nodes)-len(l.Tables))
}

// Layout is LayoutAt(1).
func (p *Plan) Layout() Layout { return p.LayoutAt(1) }

// LayoutAt places stages in layers by longest path from the inputs,
// orders each layer by barycenter sweeps to reduce edge crossings, then
// centers layers horizontally (package dag, top to bottom). Each data
// source sits one layer above the stage that reads it. The node size,
// gaps and margin are the package constants times scale (≤ 0, NaN or
// infinite reads as 1; above MaxScale reads as MaxScale), so the drawing
// grows with the interface text.
func (p *Plan) LayoutAt(scale float64) Layout {
	if !(scale > 0) || math.IsInf(scale, 1) {
		scale = 1
	}

	scale = min(scale, MaxScale)

	nodeW, nodeH := NodeWidth*scale, NodeHeight*scale

	l := Layout{Nodes: make(map[int64]*Node), NodeW: nodeW, NodeH: nodeH}
	if p == nil || len(p.Stages) == 0 {
		return l
	}

	tables, _ := p.Tables()

	g, err := p.graph(tables)
	if err != nil {
		return l // impossible: graph builds valid parents and edge ends
	}

	sizes := make([]dag.Size, g.Len())
	for i := range sizes {
		sizes[i] = dag.Size{W: nodeW, H: nodeH}
		if i >= len(p.Stages) {
			sizes[i].H = TableHeight * scale
		}
	}

	d, err := g.Layout(dag.Input{
		Dir:     dag.TopToBottom,
		Spacing: dag.Spacing{NodeGap: HGap * scale, LayerGap: VGap * scale, Margin: Margin * scale},
		Sizes:   sizes,
	}, nil)
	if err != nil {
		return l // impossible: sizes cover every node
	}

	p.fill(&l, d, g.Dropped(), sizes)
	l.DroppedTables = p.tableCount() - len(l.Tables)

	for _, n := range l.Nodes {
		if n.Table >= 0 {
			l.Tables[n.Table] = tables[TableIndex(n.ID)]
		}
	}

	return l
}

// tableCount counts every data source of the plan, past the caps too.
func (p *Plan) tableCount() int {
	n := 0
	for _, s := range p.Stages {
		n += len(stageTables(s))
	}

	return n
}

// tableKey is a data source node's dag key: above every stage ID's.
const tableKey = 1 << 62

// graph is the plan's DAG: one node per stage, in stage order, then one
// Tight node per data source, and one edge per input that names a stage
// and per data source to its reader. The dag cuts nodes from the end,
// so data sources go before any stage.
func (p *Plan) graph(tables []TableNode) (*dag.Graph, error) {
	nodes := make([]dag.Node, len(p.Stages), len(p.Stages)+len(tables))
	edges := make([]dag.Edge, 0, len(p.Stages)+len(tables))

	for i, s := range p.Stages {
		nodes[i] = dag.Node{Parent: -1, Key: uint64(s.ID)} //nolint:gosec // a key, not a size

		for _, in := range s.Inputs {
			if j, ok := p.byID[in]; ok {
				edges = append(edges, dag.Edge{From: int32(j), To: int32(i)}) //nolint:gosec // stage positions; dag cuts past MaxNodes
			}
		}
	}

	for k, t := range tables {
		j := len(nodes)
		nodes = append(nodes, dag.Node{Parent: -1, Key: tableKey + uint64(k), Flags: dag.Tight})
		edges = append(edges, dag.Edge{From: int32(j), To: int32(p.byID[t.Stage])}) //nolint:gosec // node positions; dag cuts past MaxNodes
	}

	return dag.NewGraph(nodes, edges)
}

// id is the layout ID of dag node i: a stage's ID, then TableIDs.
func (p *Plan) id(i int) int64 {
	if i < len(p.Stages) {
		return p.Stages[i].ID
	}

	return TableID(i - len(p.Stages))
}

// fill copies a dag layout into l, by stage ID and TableID; l.Tables
// gets one slot per data source laid out, by Node.Table.
func (p *Plan) fill(l *Layout, d dag.Layout, drop dag.Dropped, sizes []dag.Size) {
	l.Width, l.Height = d.Width, d.Height
	l.DroppedInputs = drop.Cut + drop.Edges

	// Every node is shown (nothing is collapsed), and each layer's orders
	// run from 0 without gaps.
	var size []int
	for _, li := range d.Layer {
		if int(li) >= len(size) {
			size = append(size, make([]int, int(li)+1-len(size))...)
		}

		size[li]++
	}

	l.Layers = make([][]int64, len(size))
	for li, n := range size {
		l.Layers[li] = make([]int64, n)
	}

	stages := 0

	for i, r := range d.Rects {
		id := p.id(i)
		layer, order := int(d.Layer[i]), int(d.Order[i])
		n := &Node{ID: id, Layer: layer, Order: order, X: r.X, Y: r.Y, W: sizes[i].W, H: sizes[i].H, Table: -1}

		if i >= len(p.Stages) {
			n.Table = len(l.Tables)
			l.Tables = append(l.Tables, TableNode{})
		} else {
			stages++
		}

		l.Nodes[id] = n
		l.Layers[layer][order] = id
	}

	l.stages = stages
	l.Dropped = len(p.Stages) - stages

	for _, r := range d.Routes {
		from, to := p.id(int(r.From)), p.id(int(r.To))
		l.Edges = append(l.Edges, Edge{From: from, To: to, A: Point(r.A), B: Point(r.B)})

		if n, ok := l.Nodes[from]; ok {
			n.Out = true
		}
	}
}

// Crossings counts edge crossings between consecutive layers for an
// ordering (edges spanning several layers are counted at their endpoints'
// relative order). Only stage-to-stage edges count.
func (p *Plan) Crossings(layers [][]int64) int {
	pos := make(map[int64][2]int)

	for li, ids := range layers {
		for oi, id := range ids {
			pos[id] = [2]int{li, oi}
		}
	}

	var segs []dag.Segment

	for _, s := range p.Stages {
		to, ok := pos[s.ID]
		if !ok {
			continue
		}

		for _, in := range s.Inputs {
			if from, ok := pos[in]; ok {
				segs = append(segs, dag.Segment{Layer: int32(from[0]), A: int32(from[1]), B: int32(to[1])}) //nolint:gosec // layer and order indices
			}
		}
	}

	return dag.Crossings(segs)
}
