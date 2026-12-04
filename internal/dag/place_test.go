package dag

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
)

const eps = 1e-9

// axes maps a rect to its layer-axis and order-axis intervals.
func axes(d Dir, r Rect) (l0, l1, o0, o1 float64) {
	if d == LeftToRight {
		return r.X, r.X + r.W, r.Y, r.Y + r.H
	}

	return r.Y, r.Y + r.H, r.X, r.X + r.W
}

func visible(l Layout, i int32) bool { return l.Layer[i] >= 0 }

// checkLayout asserts the invariants every layout keeps.
func checkLayout(t *testing.T, name string, g *Graph, in Input, l Layout) {
	t.Helper()

	errs := checkNodes(g, in, l)
	errs = append(errs, checkSiblings(g, in, l)...)
	errs = append(errs, checkRoutes(g, in, l)...)

	for i, e := range errs {
		if i == 10 {
			t.Fatalf("%s: …", name)
		}

		t.Errorf("%s: %s", name, e)
	}

	if len(errs) > 0 {
		t.FailNow()
	}
}

// checkNodes checks sizes and containment.
func checkNodes(g *Graph, in Input, l Layout) []string {
	var errs []string

	for i := range g.n {
		if !visible(l, i) {
			continue
		}

		r, s := l.Rects[i], in.Sizes[i]
		par := g.parent[i]
		lane := par >= 0 && g.flags[par]&Lanes != 0
		_, _, o0, o1 := axes(in.Dir, r)
		wantO := s.W
		if in.Dir == LeftToRight {
			wantO = s.H
		}

		switch {
		case g.group[i] && l.Layer[firstKid(g, i)] >= 0:
			if r.W < s.W-eps || r.H < s.H-eps {
				errs = append(errs, fmt.Sprintf("group %d is %vx%v, below its minimum %vx%v", i, r.W, r.H, s.W, s.H))
			}
		case lane:
			if math.Abs(o1-o0-wantO) > eps {
				errs = append(errs, fmt.Sprintf("lane %d breadth %v, want %v", i, o1-o0, wantO))
			}
		case r.W != s.W || r.H != s.H:
			errs = append(errs, fmt.Sprintf("node %d is %vx%v, want %vx%v", i, r.W, r.H, s.W, s.H))
		}

		box := Rect{in.Spacing.Margin, in.Spacing.Margin, l.Width - 2*in.Spacing.Margin, l.Height - 2*in.Spacing.Margin}
		if par >= 0 {
			box = contentBox(l.Rects[par], insetsOf(in, par))
		}

		if !inside(r, box) {
			errs = append(errs, fmt.Sprintf("node %d %+v outside its parent's content %+v", i, r, box))
		}
	}

	return errs
}

func firstKid(g *Graph, i int32) int32 { return g.kidsOf(i)[0] }

func insetsOf(in Input, i int32) Insets {
	if in.Insets == nil {
		return Insets{}
	}

	return in.Insets[i]
}

func contentBox(r Rect, in Insets) Rect {
	return Rect{r.X + in.Left, r.Y + in.Top, r.W - in.Left - in.Right, r.H - in.Top - in.Bottom}
}

func inside(r, box Rect) bool {
	return r.X >= box.X-eps && r.Y >= box.Y-eps && r.X+r.W <= box.X+box.W+eps && r.Y+r.H <= box.Y+box.H+eps
}

// checkSiblings checks that members of one level never overlap: in one
// layer they keep the node gap (0 between lanes) along the order axis, in
// different layers the layer gap along the layer axis.
func checkSiblings(g *Graph, in Input, l Layout) []string {
	var errs []string

	for s := range g.n + 1 {
		kids := g.kidsOf(s)
		gap := in.Spacing.NodeGap
		if s < g.n && g.flags[s]&Lanes != 0 {
			gap = 0
		}

		for x, a := range kids {
			for _, b := range kids[x+1:] {
				if !visible(l, a) || !visible(l, b) {
					continue
				}

				if e := separated(in, l, a, b, gap); e != "" {
					errs = append(errs, e)
				}
			}
		}
	}

	return errs
}

func separated(in Input, l Layout, a, b int32, gap float64) string {
	al0, al1, ao0, ao1 := axes(in.Dir, l.Rects[a])
	bl0, bl1, bo0, bo1 := axes(in.Dir, l.Rects[b])

	if l.Layer[a] == l.Layer[b] {
		if bo0 < ao1+gap-eps && ao0 < bo1+gap-eps {
			return fmt.Sprintf("nodes %d and %d in one layer closer than %v", a, b, gap)
		}

		return ""
	}

	if bl0 < al1+in.Spacing.LayerGap-eps && al0 < bl1+in.Spacing.LayerGap-eps {
		return fmt.Sprintf("nodes %d and %d in layers %d and %d overlap along the layer axis", a, b, l.Layer[a], l.Layer[b])
	}

	return ""
}

// checkRoutes checks ends, ports and Back.
func checkRoutes(g *Graph, in Input, l Layout) []string {
	var errs []string

	kept := make(map[int32]int, len(g.orig))
	for e, o := range g.orig {
		kept[o] = e
	}

	back := 0

	for _, r := range l.Routes {
		if !visible(l, r.From) || !visible(l, r.To) {
			errs = append(errs, fmt.Sprintf("route %+v has a hidden end", r))

			continue
		}

		a, b := ports(in.Dir, l.Rects[r.From], l.Rects[r.To])
		if r.A != a || r.B != b {
			errs = append(errs, fmt.Sprintf("route %d→%d ports %v %v, want %v %v", r.From, r.To, r.A, r.B, a, b))
		}

		e := kept[r.First]
		if want := l.Layer[g.lvlU[e]] > l.Layer[g.lvlV[e]]; r.Back != want {
			errs = append(errs, fmt.Sprintf("route %d→%d back %v, want %v", r.From, r.To, r.Back, want))
		}

		if r.Back {
			back++
		}
	}

	if back != l.Stats.Back {
		errs = append(errs, fmt.Sprintf("Stats.Back %d, routes say %d", l.Stats.Back, back))
	}

	return errs
}

func ports(d Dir, from, to Rect) (a, b Point) {
	if d == LeftToRight {
		return Point{from.X + from.W, from.Y + from.H/2}, Point{to.X, to.Y + to.H/2}
	}

	return Point{from.X + from.W/2, from.Y + from.H}, Point{to.X + to.W/2, to.Y}
}

func TestLayoutProperties(t *testing.T) {
	t.Parallel()

	for seed := range uint64(500) {
		c := randomCompoundCase(seed, seed%2 == 0)
		g := mustGraph(t, c.nodes, c.edges)

		for _, d := range []Dir{TopToBottom, LeftToRight} {
			c.in.Dir = d
			checkLayout(t, fmt.Sprintf("seed %d dir %d", seed, d), g, c.in, mustLayout(t, g, c.in))
		}
	}

	for seed := range uint64(100) {
		r := rng(seed)
		n := 1 + r.IntN(200)
		nodes, edges := flatDAG(r, n, 4)
		g := mustGraph(t, nodes, edges)
		in := randomInput(r, n, Dir(seed%2))
		checkLayout(t, fmt.Sprintf("flat seed %d", seed), g, in, mustLayout(t, g, in))
	}

	for seed := range uint64(600) {
		c := arbitraryCase(seed)
		g := mustGraph(t, c.nodes, c.edges)

		for _, d := range []Dir{TopToBottom, LeftToRight} {
			c.in.Dir = d
			checkLayout(t, fmt.Sprintf("arbitrary seed %d dir %d", seed, d), g, c.in, mustLayout(t, g, c.in))
		}
	}
}

// TestLayerMonotone checks that on graphs without cycles every edge runs
// forward and the layer gap separates its ends along the layer axis.
func TestLayerMonotone(t *testing.T) {
	t.Parallel()

	for seed := range uint64(300) {
		c := randomCompoundCase(seed, true)
		if seed%3 == 0 {
			r := rng(seed)
			n := 1 + r.IntN(200)
			c.nodes, c.edges = flatDAG(r, n, 4)
			c.in = randomInput(r, n, Dir(seed%2))
		}

		g := mustGraph(t, c.nodes, c.edges)
		l := mustLayout(t, g, c.in)

		if l.Stats.Back != 0 {
			t.Fatalf("seed %d: %d back routes in an acyclic graph", seed, l.Stats.Back)
		}

		for e := range g.lvlU {
			if p := g.parent[g.lvlU[e]]; p >= 0 && g.flags[p]&Lanes != 0 {
				continue // lanes share one layer
			}

			if !visible(l, g.lvlU[e]) {
				continue // inside a collapsed group
			}

			_, u1, _, _ := axes(c.in.Dir, l.Rects[g.lvlU[e]])
			v0, _, _, _ := axes(c.in.Dir, l.Rects[g.lvlV[e]])

			if v0 < u1+c.in.Spacing.LayerGap-eps {
				t.Fatalf("seed %d: edge %d→%d ends at %v, its target starts at %v", seed, g.from[e], g.to[e], u1, v0)
			}
		}
	}
}

func TestLiftedCycle(t *testing.T) {
	t.Parallel()

	// Frame 0 holds statements 1 and 2; table 3 sits at the top level.
	// 1 writes 3 and 2 reads it, so the frame and the table form a cycle.
	nodes := []Node{{Parent: -1}, {Parent: 0}, {Parent: 0}, {Parent: -1}}
	edges := []Edge{{1, 3}, {3, 2}}
	g := mustGraph(t, nodes, edges)
	in := uniform(4, LeftToRight)
	in.Insets = make([]Insets, 4)
	in.Insets[0] = Insets{Top: 20, Left: 8, Bottom: 8, Right: 8}

	first := mustLayout(t, g, in)
	checkLayout(t, "cycle", g, in, first)

	if first.Stats.Back != 1 || !first.Routes[0].Back || first.Routes[1].Back {
		t.Errorf("routes %+v: want only 1→3 running back", first.Routes)
	}

	for range 5 {
		if l := mustLayout(t, g, in); !reflect.DeepEqual(l, first) {
			t.Fatal("cycle laid out differently on another run")
		}
	}
}

func TestLanes(t *testing.T) {
	t.Parallel()

	nodes := []Node{{Parent: -1, Flags: Lanes}, {Parent: 0}, {Parent: 0}, {Parent: 0}, {Parent: -1}}
	edges := []Edge{{3, 1}, {1, 2}, {4, 2}}

	for _, d := range []Dir{TopToBottom, LeftToRight} {
		in := uniform(5, d)
		in.Sizes[1], in.Sizes[2], in.Sizes[3] = Size{100, 40}, Size{60, 90}, Size{80, 30}
		g := mustGraph(t, nodes, edges)
		l := mustLayout(t, g, in)
		checkLayout(t, "lanes", g, in, l)

		deep := 0.0
		for _, k := range []int32{1, 2, 3} {
			l0, l1, _, _ := axes(d, l.Rects[k])
			deep = max(deep, l1-l0)
		}

		for i, k := range []int32{1, 2, 3} {
			l0, l1, o0, _ := axes(d, l.Rects[k])
			if l.Layer[k] != 0 || l.Order[k] != int32(i) || l1-l0 != deep {
				t.Errorf("dir %d lane %d: layer %d order %d depth %v, want 0, %d, %v", d, k, l.Layer[k], l.Order[k], l1-l0, i, deep)
			}

			if i > 0 {
				if _, _, _, prev := axes(d, l.Rects[k-1]); o0 != prev {
					t.Errorf("dir %d lane %d starts at %v, the previous ends at %v", d, k, o0, prev)
				}
			}
		}
	}
}

func TestMinSize(t *testing.T) {
	t.Parallel()

	nodes := []Node{{Parent: -1}, {Parent: 0}}
	in := Input{
		Spacing: Spacing{NodeGap: 10, LayerGap: 10, Margin: 5},
		Sizes:   []Size{{500, 300}, {50, 20}},
		Insets:  []Insets{{Top: 20, Left: 6, Bottom: 4, Right: 3}, {}},
	}

	for _, d := range []Dir{TopToBottom, LeftToRight} {
		in.Dir = d
		l := mustLayout(t, mustGraph(t, nodes, nil), in)

		if l.Rects[0] != (Rect{5, 5, 500, 300}) || l.Rects[1] != (Rect{11, 25, 50, 20}) {
			t.Errorf("dir %d: group %+v member %+v; the title size wins and the member stays at the insets", d, l.Rects[0], l.Rects[1])
		}
	}
}

func TestDeterministic(t *testing.T) {
	t.Parallel()

	for seed := range uint64(50) {
		c := randomCompoundCase(seed, false)
		a := mustLayout(t, mustGraph(t, c.nodes, c.edges), c.in)
		b := mustLayout(t, mustGraph(t, c.nodes, c.edges), c.in)

		if !reflect.DeepEqual(a, b) {
			t.Fatalf("seed %d: two layouts differ", seed)
		}
	}
}

// transpose swaps the axes of a Top-to-bottom input or layout.
func transposeInput(in Input) Input {
	out := in
	out.Dir = LeftToRight
	out.Sizes = make([]Size, len(in.Sizes))
	out.Insets = nil

	if in.Insets != nil {
		out.Insets = make([]Insets, len(in.Insets))
	}

	for i, s := range in.Sizes {
		out.Sizes[i] = Size{s.H, s.W}
	}

	for i, s := range in.Insets {
		out.Insets[i] = Insets{Top: s.Left, Left: s.Top, Bottom: s.Right, Right: s.Bottom}
	}

	return out
}

func transposeLayout(l Layout) Layout {
	out := l
	out.Dir = LeftToRight
	out.Width, out.Height = l.Height, l.Width
	out.Rects = make([]Rect, len(l.Rects))
	out.Routes = nil

	if l.Routes != nil {
		out.Routes = make([]Route, len(l.Routes))
	}

	for i, r := range l.Rects {
		out.Rects[i] = Rect{r.Y, r.X, r.H, r.W}
	}

	for i, r := range l.Routes {
		r.A, r.B = Point{r.A.Y, r.A.X}, Point{r.B.Y, r.B.X}
		out.Routes[i] = r
	}

	return out
}

func TestDirectionTranspose(t *testing.T) {
	t.Parallel()

	for seed := range uint64(200) {
		c := randomCompoundCase(seed, false)
		c.in.Dir = TopToBottom
		g := mustGraph(t, c.nodes, c.edges)

		tb := mustLayout(t, g, c.in)
		lr := mustLayout(t, g, transposeInput(c.in))

		if want := transposeLayout(tb); !reflect.DeepEqual(lr, want) {
			t.Fatalf("seed %d: left-to-right layout is not the transposed top-to-bottom one", seed)
		}
	}
}

func TestEmptyAndSingle(t *testing.T) {
	t.Parallel()

	l := mustLayout(t, mustGraph(t, nil, nil), uniform(0, TopToBottom))
	if l.Width != 0 || l.Height != 0 || len(l.Rects) != 0 || len(l.Routes) != 0 || l.Stats != (Stats{}) {
		t.Errorf("empty graph: %+v", l)
	}

	in := uniform(1, LeftToRight)
	l = mustLayout(t, mustGraph(t, []Node{{Parent: -1}}, nil), in)

	if l.Width != 190+48 || l.Height != 58+48 || l.Rects[0] != (Rect{24, 24, 190, 58}) {
		t.Errorf("one node: %vx%v at %+v", l.Width, l.Height, l.Rects[0])
	}
}

func TestInputShort(t *testing.T) {
	t.Parallel()

	g := mustGraph(t, []Node{{Parent: -1}, {Parent: -1}}, nil)

	short := uniform(1, TopToBottom)
	if _, err := g.Layout(short, nil); !errors.Is(err, ErrInput) {
		t.Errorf("short Sizes: %v", err)
	}

	in := uniform(2, TopToBottom)
	in.Insets = make([]Insets, 1)

	if _, err := g.Layout(in, nil); !errors.Is(err, ErrInput) {
		t.Errorf("short Insets: %v", err)
	}

	in = uniform(2, TopToBottom)
	in.Collapsed = make([]bool, 1)

	if _, err := g.Layout(in, nil); !errors.Is(err, ErrInput) {
		t.Errorf("short Collapsed: %v", err)
	}

	if _, err := g.Layout(uniform(5, TopToBottom), nil); err != nil {
		t.Errorf("longer Sizes: %v", err)
	}
}
