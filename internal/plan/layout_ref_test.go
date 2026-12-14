package plan

import (
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"testing"

	"github.com/paulourio/bqui/internal/dag"
)

// The reference: LayoutAt and Crossings as they were before the layout
// moved onto package dag, copied verbatim except for names.

const refSweeps = 12

func refLayoutAt(p *Plan, scale float64) Layout {
	if !(scale > 0) {
		scale = 1
	}

	nodeW, nodeH := NodeWidth*scale, NodeHeight*scale
	hGap, vGap, margin := HGap*scale, VGap*scale, Margin*scale

	l := Layout{Nodes: make(map[int64]*Node), NodeW: nodeW, NodeH: nodeH}
	if p == nil || len(p.Stages) == 0 {
		return l
	}

	layer := refLayers(p)

	maxLayer := 0
	for _, s := range p.Stages {
		maxLayer = max(maxLayer, layer[s.ID])
	}

	l.Layers = make([][]int64, maxLayer+1)
	for _, s := range p.Stages {
		l.Layers[layer[s.ID]] = append(l.Layers[layer[s.ID]], s.ID)
	}

	refOrder(p, l.Layers)

	widest := 0
	for _, ids := range l.Layers {
		widest = max(widest, len(ids))
	}

	l.Width = 2*margin + float64(widest)*nodeW + float64(max(widest-1, 0))*hGap
	l.Height = 2*margin + float64(len(l.Layers))*nodeH + float64(len(l.Layers)-1)*vGap

	for li, ids := range l.Layers {
		rowW := float64(len(ids))*nodeW + float64(max(len(ids)-1, 0))*hGap
		x0 := (l.Width - rowW) / 2

		for oi, id := range ids {
			l.Nodes[id] = &Node{
				ID: id, Layer: li, Order: oi,
				X: x0 + float64(oi)*(nodeW+hGap),
				Y: margin + float64(li)*(nodeH+vGap),
			}
		}
	}

	for _, s := range p.Stages {
		to := l.Nodes[s.ID]

		for _, in := range s.Inputs {
			from, ok := l.Nodes[in]
			if !ok {
				continue
			}

			l.Edges = append(l.Edges, Edge{
				From: in, To: s.ID,
				A: dag.Point{X: from.X + nodeW/2, Y: from.Y + nodeH},
				B: dag.Point{X: to.X + nodeW/2, Y: to.Y},
			})
		}
	}

	return l
}

func refLayers(p *Plan) map[int64]int {
	layer := make(map[int64]int, len(p.Stages))
	visiting := make(map[int64]bool)

	var visit func(id int64) int

	visit = func(id int64) int {
		if l, ok := layer[id]; ok {
			return l
		}

		if visiting[id] {
			return 0
		}

		visiting[id] = true
		l := 0

		if s, ok := p.Stage(id); ok {
			for _, in := range s.Inputs {
				if _, exists := p.byID[in]; exists {
					l = max(l, visit(in)+1)
				}
			}
		}

		visiting[id] = false
		layer[id] = l

		return l
	}

	for _, s := range p.Stages {
		visit(s.ID)
	}

	return layer
}

func refOrder(p *Plan, layers [][]int64) {
	consumers := make(map[int64][]int64)

	for _, s := range p.Stages {
		for _, in := range s.Inputs {
			consumers[in] = append(consumers[in], s.ID)
		}
	}

	best := refCloneLayers(layers)
	bestX := refCrossings(p, layers)

	for sweep := range refSweeps {
		if sweep%2 == 0 {
			for li := 1; li < len(layers); li++ {
				refSortBy(layers[li], layers[li-1], func(id int64) []int64 { s, _ := p.Stage(id); return s.Inputs })
			}
		} else {
			for li := len(layers) - 2; li >= 0; li-- {
				refSortBy(layers[li], layers[li+1], func(id int64) []int64 { return consumers[id] })
			}
		}

		if x := refCrossings(p, layers); x < bestX {
			best, bestX = refCloneLayers(layers), x
		}
	}

	for i := range layers {
		copy(layers[i], best[i])
	}
}

func refSortBy(ids, ref []int64, neighbors func(int64) []int64) {
	pos := make(map[int64]float64, len(ref))
	for i, id := range ref {
		pos[id] = float64(i)
	}

	bary := make(map[int64]float64, len(ids))

	for i, id := range ids {
		sum, n := 0.0, 0

		for _, nb := range neighbors(id) {
			if x, ok := pos[nb]; ok {
				sum += x
				n++
			}
		}

		if n == 0 {
			bary[id] = float64(i)
		} else {
			bary[id] = sum / float64(n)
		}
	}

	sort.SliceStable(ids, func(a, b int) bool { return bary[ids[a]] < bary[ids[b]] })
}

func refCloneLayers(layers [][]int64) [][]int64 {
	out := make([][]int64, len(layers))
	for i, l := range layers {
		out[i] = slices.Clone(l)
	}

	return out
}

func refCrossings(p *Plan, layers [][]int64) int {
	pos := make(map[int64][2]int)

	for li, ids := range layers {
		for oi, id := range ids {
			pos[id] = [2]int{li, oi}
		}
	}

	type seg struct{ a, b, la int }

	var segs []seg

	for _, s := range p.Stages {
		to, ok := pos[s.ID]
		if !ok {
			continue
		}

		for _, in := range s.Inputs {
			if from, ok := pos[in]; ok {
				segs = append(segs, seg{from[1], to[1], from[0]})
			}
		}
	}

	n := 0

	for i := range segs {
		for j := i + 1; j < len(segs); j++ {
			if segs[i].la != segs[j].la {
				continue
			}

			if (segs[i].a-segs[j].a)*(segs[i].b-segs[j].b) < 0 {
				n++
			}
		}
	}

	return n
}

// diffLayouts compares structure exactly and coordinates within tol, and
// returns the largest coordinate difference.
func diffLayouts(got, want Layout, tol float64) (float64, error) {
	if !reflect.DeepEqual(got.Layers, want.Layers) || len(got.Nodes) != len(want.Nodes) || len(got.Edges) != len(want.Edges) {
		return 0, fmt.Errorf("structure: layers %v, want %v", got.Layers, want.Layers)
	}

	worst := max(math.Abs(got.Width-want.Width), math.Abs(got.Height-want.Height))
	if got.NodeW != want.NodeW || got.NodeH != want.NodeH {
		return 0, fmt.Errorf("node size %v×%v, want %v×%v", got.NodeW, got.NodeH, want.NodeW, want.NodeH)
	}

	for id, w := range want.Nodes {
		g, ok := got.Nodes[id]
		if !ok || g.ID != w.ID || g.Layer != w.Layer || g.Order != w.Order {
			return 0, fmt.Errorf("node %d: %+v, want %+v", id, g, w)
		}

		worst = max(worst, math.Abs(g.X-w.X), math.Abs(g.Y-w.Y))
	}

	for k, w := range want.Edges {
		g := got.Edges[k]
		if g.From != w.From || g.To != w.To {
			return 0, fmt.Errorf("edge %d: %d→%d, want %d→%d", k, g.From, g.To, w.From, w.To)
		}

		worst = max(worst, math.Abs(g.A.X-w.A.X), math.Abs(g.A.Y-w.A.Y), math.Abs(g.B.X-w.B.X), math.Abs(g.B.Y-w.B.Y))
	}

	if worst > tol {
		return worst, fmt.Errorf("coordinates differ by %g, over %g", worst, tol)
	}

	return worst, nil
}

// coordTolerance bounds the coordinate difference from the reference at
// sizes other than 13 pt, up to the caps. Package dag sums sizes along a
// row or a column where the reference multiplies, so the rounding grows
// with the drawing: about 1e-10 pt for 250 stages, and 4.4e-8 pt for one
// layer of 2,000 stages at 21 pt.
const coordTolerance = 1e-7

// capPlans are the reference test's shapes at the caps: a 2,000-stage
// chain listed in reverse, one layer of 2,000 stages, and a star whose
// source is listed last.
func capPlans() map[string]*Plan {
	var chain, wide, star [][]int64

	for i := int64(dag.MaxNodes - 1); i >= 0; i-- {
		if i > 0 {
			chain = append(chain, []int64{i, i - 1})
		} else {
			chain = append(chain, []int64{i})
		}
	}

	for i := range int64(dag.MaxNodes) {
		wide = append(wide, []int64{3*i - 3000})
	}

	for i := range int64(dag.MaxNodes - 1) {
		star = append(star, []int64{i + 1, 0})
	}

	star = append(star, []int64{0})

	return map[string]*Plan{"chain2000": planOf(chain...), "wide2000": planOf(wide...), "star1999": planOf(star...)}
}

// TestLayoutMatchesReference compares the layout with the code it
// replaced, on 400 random acyclic plans without repeated inputs and on
// the cap shapes, at every interface size from 9 to 24 pt: layers,
// orders and edges exactly, coordinates exactly at 13 pt and within
// coordTolerance elsewhere.
func TestLayoutMatchesReference(t *testing.T) {
	t.Parallel()

	plans := capPlans()
	for seed := range uint64(400) {
		plans[fmt.Sprintf("seed %d", seed)] = randomPlan(1000+seed, int(seed*7%251))
	}

	worst, at := 0.0, ""

	for name, p := range plans {
		for pt := 9; pt <= 24; pt++ {
			tol := coordTolerance
			if pt == 13 {
				tol = 0
			}

			d, err := diffLayouts(p.LayoutAt(float64(pt)/13), refLayoutAt(p, float64(pt)/13), tol)
			if err != nil {
				t.Fatalf("%s, %d stages, %d pt: %v", name, len(p.Stages), pt, err)
			}

			if d > worst {
				worst, at = d, fmt.Sprintf("%s at %d pt", name, pt)
			}
		}
	}

	t.Logf("largest coordinate difference: %g pt (%s)", worst, at)
}

func TestCrossingsMatchesReference(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(9, 9))

	for seed := range uint64(100) {
		p := randomPlan(2000+seed, 1+int(seed*3%150))
		layers := refLayoutAt(p, 1).Layers

		for range 5 {
			for _, row := range layers {
				r.Shuffle(len(row), func(i, j int) { row[i], row[j] = row[j], row[i] })
			}

			if got, want := p.Crossings(layers), refCrossings(p, layers); got != want {
				t.Fatalf("seed %d: %d crossings, want %d", seed, got, want)
			}
		}
	}
}

// planOf builds a plan from stage IDs and their inputs, in order.
func planOf(stages ...[]int64) *Plan {
	p := &Plan{byID: map[int64]int{}, Insights: map[int64][]string{}}

	for _, s := range stages {
		st := Stage{ID: s[0], Inputs: s[1:]}
		p.byID[st.ID] = len(p.Stages)
		p.Stages = append(p.Stages, st)
	}

	return p
}

// TestLayoutDeviations pins where the layout differs from the reference
// on plans BigQuery does not return: cycles, self-loops, repeated inputs
// and repeated stage IDs. Each lays out deterministically with every
// stage placed in Layers.
func TestLayoutDeviations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		plan   *Plan
		layers [][]int64
		edges  int
		nodes  int // distinct stage IDs
	}{
		// The reference let the edge back to a stage on its search stack
		// add a layer, leaving layer 0 empty: [[] [2] [1]].
		{"two-stage cycle", planOf([]int64{1, 2}, []int64{2, 1}), [][]int64{{2}, {1}}, 2, 2},
		// The reference pushed stage 1 down a layer and drew 1→1.
		{"self-loop", planOf([]int64{1, 1}, []int64{2, 1}), [][]int64{{1}, {2}}, 1, 2},
		// The reference drew 1→3 twice and weighted it twice.
		{"repeated input", planOf([]int64{1}, []int64{2}, []int64{3, 1, 1, 2}), [][]int64{{1, 2}, {3}}, 2, 3},
		// Review finding 7: two stages with ID 2. The reference put both
		// in layer 0, [[1 2 2]]; each listed stage is now a node of its
		// own, and Nodes keeps the last one listed.
		{"repeated stage ID", planOf([]int64{1}, []int64{2, 1}, []int64{2}), [][]int64{{1, 2}, {2}}, 1, 2},
	}

	for _, c := range cases {
		l := c.plan.LayoutAt(1)

		if !reflect.DeepEqual(l.Layers, c.layers) || len(l.Edges) != c.edges || len(l.Nodes) != c.nodes {
			t.Errorf("%s: layers %v with %d edges and %d nodes, want %v with %d and %d", c.name, l.Layers, len(l.Edges), len(l.Nodes), c.layers, c.edges, c.nodes)
		}

		if again := c.plan.LayoutAt(1); !reflect.DeepEqual(again, l) {
			t.Errorf("%s: two layouts differ", c.name)
		}
	}
}

func TestLayoutCap(t *testing.T) {
	t.Parallel()

	l := chainPlan(dag.MaxNodes + 1).Layout()

	// The last stage and its one input are left out.
	if len(l.Nodes) != dag.MaxNodes || l.Dropped != 1 || l.DroppedInputs != 1 || len(l.Layers) != dag.MaxNodes {
		t.Errorf("over the cap: %d nodes, %d layers, dropped %d stages and %d inputs", len(l.Nodes), len(l.Layers), l.Dropped, l.DroppedInputs)
	}

	if _, ok := l.Nodes[dag.MaxNodes]; ok {
		t.Error("the stage past the cap has a node")
	}

	control := chainPlan(dag.MaxNodes)
	if l := control.Layout(); len(l.Nodes) != dag.MaxNodes || l.Dropped != 0 || l.DroppedInputs != 0 || control.Crossings(l.Layers) != 0 {
		t.Errorf("control: %d nodes, dropped %d", len(l.Nodes), l.Dropped)
	}

	// Review finding 3: a cut source feeding 50 kept stages is one stage
	// left out, not 51.
	stages := make([][]int64, 0, dag.MaxNodes+1)
	for i := range int64(dag.MaxNodes) {
		if i < 50 {
			stages = append(stages, []int64{i, 9999})
		} else {
			stages = append(stages, []int64{i})
		}
	}

	stages = append(stages, []int64{9999})
	if l := planOf(stages...).Layout(); l.Dropped != 1 || l.DroppedInputs != 50 || len(l.Nodes) != dag.MaxNodes {
		t.Errorf("cut source: %d nodes, dropped %d stages and %d inputs, want 1 and 50", len(l.Nodes), l.Dropped, l.DroppedInputs)
	}
}

func benchPlans(b *testing.B) map[string]*Plan {
	b.Helper()

	plans := map[string]*Plan{"fixture": fixture(b), "synthetic200": synthetic(200), "random2000": randomPlan(77, 2000)}

	if l := plans["random2000"].Layout(); l.Dropped+l.DroppedInputs != 0 {
		b.Fatalf("random2000 crosses a cap: %d stages and %d inputs dropped", l.Dropped, l.DroppedInputs)
	}

	return plans
}

// BenchmarkLayoutAt and BenchmarkRefLayoutAt are the A/B of the move to
// package dag: same binary, same plans.
func BenchmarkLayoutAt(b *testing.B) {
	for name, p := range benchPlans(b) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				p.LayoutAt(1)
			}
		})
	}
}

func BenchmarkRefLayoutAt(b *testing.B) {
	for name, p := range benchPlans(b) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				refLayoutAt(p, 1)
			}
		})
	}
}
