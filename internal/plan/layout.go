package plan

import (
	"github.com/paulourio/bqui/internal/dag"
)

// Node geometry (points) at scale 1, the default interface size.
const (
	NodeWidth  = 190.0
	NodeHeight = 58.0
	HGap       = 36.0
	VGap       = 56.0
	Margin     = 24.0
)

// Point is a layout coordinate (origin top-left, y grows downward).
type Point struct{ X, Y float64 }

// Node is a laid-out stage.
type Node struct {
	ID           int64
	Layer, Order int
	X, Y         float64 // top-left corner
}

// Edge connects an input stage (From) to a consumer (To).
type Edge struct {
	From, To int64
	A, B     Point // bottom-center of From → top-center of To
}

// Layout is a layered drawing of the stage DAG, inputs on top.
type Layout struct {
	Nodes         map[int64]*Node
	Edges         []Edge
	Width, Height float64
	Layers        [][]int64
	// NodeW and NodeH are every node's size at the layout's scale.
	NodeW, NodeH float64
	// Dropped counts the stages left out past dag.MaxNodes, the last ones
	// listed; zero for every plan BigQuery has returned so far. They have
	// no entry in Nodes, so the view can say "Showing len(Nodes) of
	// len(Nodes)+Dropped stages".
	Dropped int
	// DroppedInputs counts the stage inputs left out: those that read a
	// stage left out, and those past dag.MaxEdges.
	DroppedInputs int
}

// Layout is LayoutAt(1).
func (p *Plan) Layout() Layout { return p.LayoutAt(1) }

// LayoutAt places stages in layers by longest path from the inputs,
// orders each layer by barycenter sweeps to reduce edge crossings, then
// centers layers horizontally (package dag, top to bottom). The node
// size, gaps and margin are the package constants times scale (≤ 0 or
// NaN reads as 1), so the drawing grows with the interface text.
func (p *Plan) LayoutAt(scale float64) Layout {
	if !(scale > 0) {
		scale = 1
	}

	nodeW, nodeH := NodeWidth*scale, NodeHeight*scale

	l := Layout{Nodes: make(map[int64]*Node), NodeW: nodeW, NodeH: nodeH}
	if p == nil || len(p.Stages) == 0 {
		return l
	}

	g, err := p.graph()
	if err != nil {
		return l // impossible: graph builds valid parents and edge ends
	}

	sizes := make([]dag.Size, g.Len())
	for i := range sizes {
		sizes[i] = dag.Size{W: nodeW, H: nodeH}
	}

	d, err := g.Layout(dag.Input{
		Dir:     dag.TopToBottom,
		Spacing: dag.Spacing{NodeGap: HGap * scale, LayerGap: VGap * scale, Margin: Margin * scale},
		Sizes:   sizes,
	}, nil)
	if err != nil {
		return l // impossible: sizes cover every node
	}

	p.fill(&l, d, g.Dropped())

	return l
}

// graph is the stage DAG: one node per stage, in stage order, and one
// edge per input that names a stage.
func (p *Plan) graph() (*dag.Graph, error) {
	nodes := make([]dag.Node, len(p.Stages))
	edges := make([]dag.Edge, 0, len(p.Stages))

	for i, s := range p.Stages {
		nodes[i] = dag.Node{Parent: -1, Key: uint64(s.ID)} //nolint:gosec // a key, not a size

		for _, in := range s.Inputs {
			if j, ok := p.byID[in]; ok {
				edges = append(edges, dag.Edge{From: int32(j), To: int32(i)}) //nolint:gosec // stage positions; dag cuts past MaxNodes
			}
		}
	}

	return dag.NewGraph(nodes, edges)
}

// fill copies a dag layout into l, by stage ID.
func (p *Plan) fill(l *Layout, d dag.Layout, drop dag.Dropped) {
	l.Width, l.Height = d.Width, d.Height
	l.Dropped, l.DroppedInputs = drop.Nodes, drop.Cut+drop.Edges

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

	for i, r := range d.Rects {
		id := p.Stages[i].ID
		layer, order := int(d.Layer[i]), int(d.Order[i])
		l.Nodes[id] = &Node{ID: id, Layer: layer, Order: order, X: r.X, Y: r.Y}
		l.Layers[layer][order] = id
	}

	for _, r := range d.Routes {
		l.Edges = append(l.Edges, Edge{From: p.Stages[r.From].ID, To: p.Stages[r.To].ID, A: Point(r.A), B: Point(r.B)})
	}
}

// Crossings counts edge crossings between consecutive layers for an
// ordering (edges spanning several layers are counted at their endpoints'
// relative order).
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
