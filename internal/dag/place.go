package dag

// Dir is the direction of the layer axis.
type Dir uint8

// Directions.
const (
	TopToBottom Dir = iota // layers are rows; the plan's Execution graph
	LeftToRight            // layers are columns; the lineage default
)

// Size is a width and a height in points.
type Size struct{ W, H float64 }

// Point is a position; origin top-left, y down.
type Point struct{ X, Y float64 }

// Rect is a rectangle; origin top-left, y down.
type Rect struct{ X, Y, W, H float64 }

// Insets pad an expanded group's content, title bar included, in screen
// directions: Top stays the top edge in both directions.
type Insets struct{ Top, Left, Bottom, Right float64 }

// Spacing is in final points (the caller applies the interface scale).
type Spacing struct {
	NodeGap  float64 // between neighbours in a layer
	LayerGap float64 // between layers
	Margin   float64 // around the whole drawing
}

// Input is one view of a graph: everything that may change without a
// rebuild. Sizes, Insets and Collapsed are indexed by node and must be at
// least Graph.Len() long (Insets and Collapsed may be nil).
type Input struct {
	Dir     Dir
	Spacing Spacing
	// Sizes is each leaf's size, a collapsed group's size, and an expanded
	// group's minimum size (its title). Never transposed by Dir.
	Sizes  []Size
	Insets []Insets
	// Collapsed draws a group as one node of its Sizes entry, hiding its
	// members; an edge with an end inside it moves to the group, and the
	// edges that then join the same two nodes merge into one Route. It is
	// ignored on leaves. Collapsing or expanding needs no new Graph.
	Collapsed []bool
}

// Route is one drawn edge between visible nodes.
type Route struct {
	From, To int32 // visible endpoints (a collapsed group stands for its members)
	A, B     Point // centre of From's out side, centre of To's in side
	First    int32 // index of the first input edge it stands for
	Count    int32 // input edges merged into it
	// Back marks a route that runs against the layer order: the edge
	// closes a cycle, possibly one that lifting made. Its ends' level
	// members sit in a later and an earlier layer. An edge between two
	// lanes stays in one layer and is not Back; elsewhere the layering
	// never puts both ends of an edge in one layer.
	Back bool
}

// Stats describe one Layout call; deterministic for a given input.
type Stats struct {
	Levels    int // groups (and the top level) laid out
	Crossings int // sum of each level's crossings, as Crossings counts them
	Back      int // routes with Back set
}

// Layout is a laid-out view. Per-node slices are indexed like the graph.
type Layout struct {
	Dir           Dir
	Width, Height float64
	Rects         []Rect  // absolute; zero for hidden nodes
	Layer         []int32 // layer within the parent's level; -1 when hidden
	Order         []int32 // position within that layer; -1 when hidden
	Routes        []Route // ordered by First
	Stats         Stats

	cull cullIndex
}

// span is an extent along the layer axis (l) and the order axis (o).
type span struct{ l, o float64 }

// pad is Insets mapped to the layer and order axes.
type pad struct{ lBefore, lAfter, oBefore, oAfter float64 }

// placer holds one Layout call's state.
type placer struct {
	g     *Graph
	in    Input
	ord   *orderer
	cache *Cache
	out   *Layout

	shown, expanded []bool
	rep             []int32 // visible node standing for each node
	ext             []span  // extent of each shown node
	loc             []span  // position inside its parent's content box
	stats           Stats

	thick, start, row []float64 // per-layer scratch
}

// Layout lays the graph out for in. c may be nil (no caching); a non-nil
// cache changes only speed, never the result.
func (g *Graph) Layout(in Input, c *Cache) (Layout, error) {
	n := int(g.n)
	if len(in.Sizes) < n || (in.Insets != nil && len(in.Insets) < n) || (in.Collapsed != nil && len(in.Collapsed) < n) {
		return Layout{}, ErrInput
	}

	l := Layout{
		Dir:   in.Dir,
		Rects: make([]Rect, n),
		Layer: make([]int32, n),
		Order: make([]int32, n),
	}

	p := &placer{
		g: g, in: in, ord: newOrderer(g.maxK, g.maxE), cache: c, out: &l,
		shown: make([]bool, n), expanded: make([]bool, n), rep: make([]int32, n),
		ext: make([]span, n), loc: make([]span, n),
		thick: make([]float64, g.maxK+1), start: make([]float64, g.maxK+1), row: make([]float64, g.maxK+1),
	}

	p.visibility()
	p.layoutGroups()
	p.absolute()
	p.routes()
	p.buildCull()

	l.Stats = p.stats

	return l, nil
}

// visibility marks the shown nodes and the expanded groups, and finds
// the shown node that stands for each node: itself, or its outermost
// collapsed ancestor. Parents precede members, so one pass suffices.
func (p *placer) visibility() {
	for i := range p.g.n {
		par := p.g.parent[i]
		p.shown[i] = par < 0 || p.expanded[par]
		p.expanded[i] = p.shown[i] && p.g.group[i] && (p.in.Collapsed == nil || !p.in.Collapsed[i])

		switch {
		case p.shown[i]:
			p.rep[i] = i
		case p.shown[par]:
			p.rep[i] = par
		default:
			p.rep[i] = p.rep[par]
		}
	}
}

// layoutGroups lays out every shown expanded group, members before
// their groups (members have larger indices), then the top level.
func (p *placer) layoutGroups() {
	for grp := p.g.n - 1; grp >= 0; grp-- {
		if p.expanded[grp] {
			p.ext[grp] = p.level(grp)
		}
	}

	c := p.level(p.g.n)
	if len(p.g.kidsOf(p.g.n)) == 0 {
		return
	}

	m := p.in.Spacing.Margin
	p.out.Width, p.out.Height = p.screen(span{c.l + 2*m, c.o + 2*m})
}

// level orders and places the members of slot s and returns the extent
// of the group (its content's extent for the top level).
func (p *placer) level(s int32) span {
	kids := p.g.kidsOf(s)
	if len(kids) == 0 {
		return span{}
	}

	flags := Flags(0)
	if s < p.g.n {
		flags = p.g.flags[s]
	}

	ord := p.ordering(s, flags)
	p.stats.Levels++
	p.stats.Crossings += ord.crossings

	for j := range len(ord.lstart) - 1 {
		for i, m := range ord.lay[ord.lstart[j]:ord.lstart[j+1]] {
			p.out.Layer[kids[m]], p.out.Order[kids[m]] = i32(j), i32(i)
		}
	}

	for _, k := range kids {
		if !p.expanded[k] {
			p.ext[k] = p.mapSize(p.in.Sizes[k])
		}
	}

	gap := p.in.Spacing.NodeGap
	if flags&Lanes != 0 {
		gap = 0
		p.stretch(kids)
	}

	content := p.place(kids, ord, gap)
	if s == p.g.n {
		return content
	}

	pd := p.pad(s)
	ext := span{pd.lBefore + content.l + pd.lAfter, pd.oBefore + content.o + pd.oAfter}
	minExt := p.mapSize(p.in.Sizes[s])

	return span{max(ext.l, minExt.l), max(ext.o, minExt.o)}
}

// ordering returns the level's layering and order, from the cache when
// it holds them. Trivial levels never touch the cache.
func (p *placer) ordering(s int32, flags Flags) ordering {
	k, edges := len(p.g.kidsOf(s)), p.g.edgesOf(s)
	e := len(edges) / 2

	if trivial(k, e, flags) {
		return p.ord.trivialOrder(k)
	}

	p.ord.tight = p.ord.tight[:0]
	for _, m := range p.g.kidsOf(s) {
		p.ord.tight = append(p.ord.tight, p.g.flags[m]&Tight != 0)
	}

	if p.cache == nil {
		return p.ord.order(k, edges)
	}

	key := p.g.cacheKeyOf(s)
	if ord, ok := p.cache.get(key, k, e, p.ord); ok {
		return ord
	}

	ord := p.ord.order(k, edges)
	p.cache.put(key, k, e, ord)

	return ord
}

// stretch gives every lane the deepest lane's layer-axis extent.
func (p *placer) stretch(kids []int32) {
	deepest := 0.0
	for _, k := range kids {
		deepest = max(deepest, p.ext[k].l)
	}

	for _, k := range kids {
		p.ext[k].l = deepest
	}
}

// place sets each member's position inside the content box: layers
// stacked along the layer axis, each member centred in its layer's
// thickness, each row centred along the order axis. It returns the
// content's extent.
func (p *placer) place(kids []int32, ord ordering, gap float64) span {
	nl := len(ord.lstart) - 1
	thick, start, row := p.thick[:nl], p.start[:nl], p.row[:nl]
	breadth := 0.0

	for j := range nl {
		thick[j], row[j] = 0, 0

		for i, m := range ord.lay[ord.lstart[j]:ord.lstart[j+1]] {
			e := p.ext[kids[m]]
			thick[j] = max(thick[j], e.l)
			row[j] += e.o

			if i > 0 {
				row[j] += gap
			}
		}

		breadth = max(breadth, row[j])
	}

	depth := 0.0

	for j := range nl {
		if j > 0 {
			depth += p.in.Spacing.LayerGap
		}

		start[j] = depth
		depth += thick[j]
	}

	for j := range nl {
		o := (breadth - row[j]) / 2

		for i, m := range ord.lay[ord.lstart[j]:ord.lstart[j+1]] {
			k := kids[m]
			if i > 0 {
				o += gap
			}

			p.loc[k] = span{start[j] + (thick[j]-p.ext[k].l)/2, o}
			o += p.ext[k].o
		}
	}

	return span{depth, breadth}
}

// absolute turns positions inside parents into rectangles, parents first.
func (p *placer) absolute() {
	abs := make([]span, p.g.n)
	m := p.in.Spacing.Margin

	for i := range p.g.n {
		if !p.shown[i] {
			p.out.Layer[i], p.out.Order[i] = -1, -1

			continue
		}

		origin := span{m, m}
		if par := p.g.parent[i]; par >= 0 {
			pd := p.pad(par)
			origin = span{abs[par].l + pd.lBefore, abs[par].o + pd.oBefore}
		}

		abs[i] = span{origin.l + p.loc[i].l, origin.o + p.loc[i].o}
		x, y := p.screen(abs[i])
		w, h := p.screen(p.ext[i])
		p.out.Rects[i] = Rect{x, y, w, h}
	}
}

// routes draws one route per distinct pair of visible ends, in input
// edge order. An edge inside one collapsed group draws nothing. When it
// draws, the level that holds the edge is shown and expanded, so its
// members have layers.
func (p *placer) routes() {
	at := make(map[uint64]int32, len(p.g.from))
	p.out.Routes = make([]Route, 0, len(p.g.from))

	for e := range p.g.from {
		u, v := p.rep[p.g.from[e]], p.rep[p.g.to[e]]
		if u == v {
			continue
		}

		key := uint64(u)<<32 | uint64(v) //nolint:gosec // u, v are node indices in [0, MaxNodes)
		if r, ok := at[key]; ok {
			p.out.Routes[r].Count++

			continue
		}

		back := p.out.Layer[p.g.lvlU[e]] > p.out.Layer[p.g.lvlV[e]]
		if back {
			p.stats.Back++
		}

		at[key] = i32(len(p.out.Routes))
		p.out.Routes = append(p.out.Routes, Route{
			From: u, To: v, A: p.port(u, true), B: p.port(v, false),
			First: p.g.orig[e], Count: 1, Back: back,
		})
	}
}

// port is the centre of a node's out side (out) or in side.
func (p *placer) port(i int32, out bool) Point {
	r := p.out.Rects[i]

	switch {
	case p.in.Dir == LeftToRight && out:
		return Point{r.X + r.W, r.Y + r.H/2}
	case p.in.Dir == LeftToRight:
		return Point{r.X, r.Y + r.H/2}
	case out:
		return Point{r.X + r.W/2, r.Y + r.H}
	default:
		return Point{r.X + r.W/2, r.Y}
	}
}

// mapSize maps a screen size to the layer and order axes.
func (p *placer) mapSize(s Size) span {
	if p.in.Dir == LeftToRight {
		return span{s.W, s.H}
	}

	return span{s.H, s.W}
}

// screen maps a layer/order pair back to screen x and y (or w and h).
func (p *placer) screen(s span) (x, y float64) {
	if p.in.Dir == LeftToRight {
		return s.l, s.o
	}

	return s.o, s.l
}

// pad maps group g's insets to the layer and order axes.
func (p *placer) pad(grp int32) pad {
	if p.in.Insets == nil {
		return pad{}
	}

	in := p.in.Insets[grp]
	if p.in.Dir == LeftToRight {
		return pad{in.Left, in.Right, in.Top, in.Bottom}
	}

	return pad{in.Top, in.Bottom, in.Left, in.Right}
}
