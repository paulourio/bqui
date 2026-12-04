package lineage

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/lsp"
)

// input is one statement of the document with its facts.
type input struct {
	st lsp.StatementInfo
	f  *facts
}

// place is where a node or frame points the editor: a byte offset in
// one input's text.
type place struct{ in, off int32 }

// nameKey is a written or read name: temp and permanent tables of one
// name are different tables.
type nameKey struct {
	temp bool
	name string
}

// boxKey counts boxes of one kind and target, for stable keys.
type boxKey struct {
	kind    NodeKind
	op      Op
	target  string
	dynamic bool
}

// interner keeps one copy of each string.
type interner struct {
	index map[string]uint32
	list  []string
}

func (s *interner) id(v string) uint32 {
	if i, ok := s.index[v]; ok {
		return i
	}

	if s.index == nil {
		s.index = make(map[string]uint32)
	}

	// A copy: v may be a substring of a statement text that the graph
	// must not keep alive.
	v = strings.Clone(v)
	i := uint32(len(s.list)) //nolint:gosec // G115: bounded by MaxNodes and MaxFrames
	s.index[v] = i
	s.list = append(s.list, v)

	return i
}

// linker turns facts into a graph. It walks the inputs in order, keeps
// the current version of every name, and emits nodes so that every edge
// runs from a lower index to a higher one.
type linker struct {
	ins        []input
	nodes      []Node
	at         []place
	edges      [][2]int32
	outDeg     []int32
	alias      []int32 // a node merged into a later one; -1 for none
	strs       interner
	cur        map[nameKey]int32
	ordinals   map[boxKey]int
	sawUnknown bool
	lastResult int32
	notes      Notes
	firstDyn   place
	firstBad   place
	cutAt      place
	done       bool  // a bound stopped the build
	lastNum    int32 // the number of the last unit emitted
	base       int32 // statements before the current input
	emitted    int   // units emitted so far

	// Frames (frames.go).
	frames    []Frame
	framePl   []place
	open      []openFrame
	journal   []undo
	nonLane   int // materialized frames that are not lanes
	frameOrd  map[frameKey]int
	curFrame  int32 // the frame of the box being emitted
	loopReads []LoopRead
	loopSeen  map[[2]int32]bool
	mergedIn  map[int32]int32 // merged version → the laned frame it merges
}

// newLinker starts a graph; feed it the statements in order with input,
// then call finish.
func newLinker() *linker {
	return &linker{
		cur: make(map[nameKey]int32), ordinals: make(map[boxKey]int), lastResult: -1,
		firstDyn: place{in: -1}, firstBad: place{in: -1}, cutAt: place{in: -1},
		frameOrd: make(map[frameKey]int), loopSeen: make(map[[2]int32]bool), curFrame: -1,
		mergedIn: make(map[int32]int32),
	}
}

// input links the next statement; false once a bound has stopped the
// build (at this statement or before it), so the caller parses no more.
func (l *linker) input(in input) bool {
	if l.done {
		return false
	}

	i := i32(len(l.ins))
	l.ins = append(l.ins, in)

	if in.f.failed {
		l.unparsed(i)
	}

	for k := range in.f.units {
		u := &in.f.units[k]
		l.moveTo(i, in.f, u.frame)

		if l.done || !l.emit(i, l.base, u) {
			return false
		}
	}

	l.moveTo(i, in.f, -1)

	if l.done {
		return false
	}

	l.base += in.f.count

	return true
}

func (l *linker) unparsed(i int32) {
	l.notes.Unparsed++

	if l.firstBad.in < 0 {
		l.firstBad = place{in: i}
	}
}

// cost is how many nodes and edges a unit may add, at most.
func cost(u *unit) (nodes, edges int) {
	reads, deps := len(u.reads), len(u.finalDeps)

	for i := range u.ctes {
		reads += len(u.ctes[i].reads)

		if i < MaxCTEs {
			deps += len(u.ctes[i].deps)

			continue
		}

		// Between two folded entries a dep is a self-edge, never drawn.
		for _, j := range u.ctes[i].deps {
			if j < MaxCTEs {
				deps++
			}
		}
	}

	extra := 0
	if u.target.name != "" {
		extra++
	}

	versionEdge := 0
	if u.inPlace {
		versionEdge = 1 // from the version it modifies
	}

	if u.query {
		extra++
	}

	nodes, edges = 1+reads+extra, reads+deps+extra+versionEdge

	if u.hasWith {
		c := len(u.ctes)
		nodes += min(c, MaxCTEs) + 1

		if c > MaxCTEs {
			nodes++
		}
	}

	return nodes, edges
}

// stop ends the build at unit u of input in.
func (l *linker) stop(c Cut, in int32, u *unit, num int32) bool {
	l.notes.Cut, l.notes.CutStmt = c, num
	l.cutAt = place{in: in, off: u.offset}
	l.done = true

	return false
}

// emit adds one unit's nodes and edges; false when a bound stops the
// build at it.
func (l *linker) emit(in, base int32, u *unit) bool {
	num := base + u.seq

	switch n, e := cost(u); {
	case len(l.nodes)+n > MaxNodes:
		return l.stop(CutNodes, in, u, num)
	case len(l.edges)+e > MaxEdges:
		return l.stop(CutEdges, in, u, num)
	case !l.materialize(in):
		return l.stop(CutFrames, in, u, num)
	}

	l.lastNum = num

	// Reads first, so that every edge points forward; CTE reads before
	// the final query's, in source order, so a table's position is its
	// first read.
	cteReads := make([][]int32, len(u.ctes))
	for i := range u.ctes {
		cteReads[i] = l.readAll(in, u.ctes[i].reads)
	}

	boxReads := l.readAll(in, u.reads)

	box := l.box(in, num, u)
	out := box

	if u.hasWith {
		out = l.ctes(in, box, u, cteReads)
	}

	for _, src := range boxReads {
		l.edge(src, out)
	}

	if u.target.name != "" {
		l.write(in, u, out)
	}

	if u.query {
		r := l.add(Node{Kind: KindResult, Stmt: num, Parent: -1}, place{in: in, off: u.offset})
		l.edge(out, r)
		l.lastResult = r
	}

	l.recordLoop(box, u)

	return true
}

// add appends a node and returns its index.
func (l *linker) add(n Node, p place) int32 {
	n.Frame = -1
	if n.Kind == KindBox || n.Kind == KindDynamic || n.Parent >= 0 {
		n.Frame = l.curFrame
	}

	l.nodes = append(l.nodes, n)
	l.at = append(l.at, p)
	l.outDeg = append(l.outDeg, 0)
	l.alias = append(l.alias, -1)

	return i32(len(l.nodes) - 1)
}

func (l *linker) edge(src, dst int32) {
	if src == dst {
		return
	}

	l.edges = append(l.edges, [2]int32{src, dst})
	l.outDeg[src]++
}

// readAll resolves refs to their current nodes.
func (l *linker) readAll(in int32, refs []ref) []int32 {
	out := make([]int32, len(refs))
	for i, r := range refs {
		out[i] = l.read(in, r)
	}

	return out
}

// read resolves one ref: a temp table when it is written _SESSION.name
// or an unqualified name with a current temp version, else a table.
func (l *linker) read(in int32, r ref) int32 {
	tk := nameKey{temp: true, name: r.name}

	if id, ok := l.cur[tk]; ok && (r.session || !r.qualified) {
		return id
	}

	if r.session {
		id := l.add(Node{Kind: KindTemp, Name: l.strs.id(r.name), Parent: -1}, place{in: in, off: r.offset})
		l.cur[tk] = id

		return id
	}

	k := nameKey{name: r.name}

	id, ok := l.cur[k]
	if !ok {
		id = l.add(Node{Kind: KindTable, Name: l.strs.id(r.name), Parent: -1}, place{in: in, off: r.offset})
		l.cur[k] = id
	}

	// After a dynamic box, an unqualified name that is not a known temp
	// table may be one the dynamic SQL created.
	if l.sawUnknown && !r.qualified {
		l.nodes[id].Flags |= FlagUnknown
	}

	return id
}

// box adds a unit's statement box.
func (l *linker) box(in, num int32, u *unit) int32 {
	kind := KindBox
	if u.unknown {
		kind = KindDynamic
	}

	var flags NodeFlags
	if u.dynamic {
		flags |= FlagDynamic
	}

	bk := boxKey{kind: kind, op: u.op, target: u.target.name, dynamic: u.dynamic}
	if kind == KindDynamic {
		bk = boxKey{kind: kind, target: u.label}
	}

	ord := l.ordinals[bk]
	l.ordinals[bk] = ord + 1

	key := newHasher(byte(kind)).int(int(u.op)).str(bk.target).byte(boolByte(u.dynamic)).int(ord).sum()

	id := l.add(Node{
		Key: key, Kind: kind, Op: u.op, Flags: flags, Name: l.strs.id(u.label), Stmt: num, Parent: -1,
	}, place{in: in, off: u.offset})

	if u.unknown {
		l.notes.Dynamic++
		l.sawUnknown = true

		if l.firstDyn.in < 0 {
			l.firstDyn = place{in: in, off: u.offset}
		}
	}

	return id
}

func boolByte(b bool) byte {
	if b {
		return 1
	}

	return 0
}

// ctes adds a box's CTE nodes, the "+N more" node and the final query,
// with their edges, and returns the final query's node.
func (l *linker) ctes(in, box int32, u *unit, cteReads [][]int32) int32 {
	boxKey := l.nodes[box].Key
	nodeOf := make([]int32, len(u.ctes))
	seen := make(map[string]int, len(u.ctes))

	var more int32 = -1

	for i := range u.ctes {
		c := &u.ctes[i]

		if i >= MaxCTEs {
			if more < 0 {
				name := "+" + strconv.Itoa(len(u.ctes)-MaxCTEs) + " more"
				more = l.add(Node{
					Key: newHasher(byte(KindMore)).u64(boxKey).sum(), Kind: KindMore, Name: l.strs.id(name), Parent: box,
				}, place{in: in, off: c.offset})
			}

			nodeOf[i] = more

			continue
		}

		ord := seen[c.name]
		seen[c.name] = ord + 1

		var flags NodeFlags
		if c.loop {
			flags = FlagLoop
		}

		nodeOf[i] = l.add(Node{
			Key:  newHasher(byte(KindCTE)).u64(boxKey).str(c.name).int(ord).sum(),
			Kind: KindCTE, Flags: flags, Name: l.strs.id(c.name), Parent: box,
		}, place{in: in, off: c.offset})
	}

	final := l.add(Node{
		Key: newHasher(byte(KindFinal)).u64(boxKey).sum(), Kind: KindFinal, Name: l.strs.id("SELECT"), Parent: box,
	}, place{in: in, off: u.finalOff})

	for i := range u.ctes {
		for _, src := range cteReads[i] {
			l.edge(src, nodeOf[i])
		}

		for _, j := range u.ctes[i].deps {
			l.edge(nodeOf[j], nodeOf[i])
		}
	}

	for _, j := range u.finalDeps {
		l.edge(nodeOf[j], final)
	}

	return final
}

// write adds the version a unit writes.
func (l *linker) write(in int32, u *unit, out int32) {
	t := u.target
	_, isTemp := l.cur[nameKey{temp: true, name: t.name}]
	temp := u.tempWrite || t.session || (!t.qualified && isTemp)

	n := Node{Kind: KindTable, Flags: FlagWritten, Name: l.strs.id(t.name), Parent: -1}
	if temp {
		n = Node{Kind: KindTemp, Name: l.strs.id(t.name), Parent: -1}
	}

	key := nameKey{temp: temp, name: t.name}
	prev, hadPrev := l.cur[key]

	id := l.add(n, place{in: in, off: t.offset}) // at the written name
	l.edge(out, id)

	// An in-place write's new version derives from the old one: a
	// version edge, not a read edge into the box.
	if u.inPlace && hadPrev {
		l.edge(prev, id)
	}

	l.set(key, id)
}

// finish compacts the provisional graph and fills versions, result
// names, keys and positions.
func (l *linker) finish() Graph {
	g := Graph{}
	keep, renum := l.compact()

	g.Nodes = make([]Node, 0, keep)

	var places []place

	for i, n := range l.nodes {
		if renum[i] >= 0 {
			g.Nodes = append(g.Nodes, n)
			places = append(places, l.at[i])
		}
	}

	g.Out, g.Adj = l.csr(renum, len(g.Nodes))
	g.Frames = l.frames
	l.assignFrames(&g, renum)
	l.versions(&g)
	g.LoopReads = l.loops(renum)

	if l.lastResult >= 0 {
		l.lastResult = renum[l.resolve(l.lastResult)]
	}

	l.results(&g)
	g.Strings = l.strs.list
	g.Notes = l.notes

	l.positions(&g, places, l.framePl)

	return g
}

// resolve follows merges to the node that stands for i.
func (l *linker) resolve(i int32) int32 {
	for l.alias[i] >= 0 {
		i = l.alias[i]
	}

	return i
}

// compact numbers the nodes that survive merges, in order; renum maps a
// provisional index to its final one, -1 for a merged node.
func (l *linker) compact() (keep int, renum []int32) {
	renum = make([]int32, len(l.nodes))

	for i := range l.nodes {
		if l.alias[i] >= 0 {
			renum[i] = -1

			continue
		}

		renum[i] = i32(keep)
		keep++
	}

	return keep, renum
}

// csr rewrites the edges through merges and renumbering, sorts and
// dedupes them, and builds the CSR arrays.
func (l *linker) csr(renum []int32, n int) (out, adj []int32) {
	pairs := make([][2]int32, 0, len(l.edges))

	for _, e := range l.edges {
		s, d := renum[l.resolve(e[0])], renum[l.resolve(e[1])]
		if s != d {
			pairs = append(pairs, [2]int32{s, d})
		}
	}

	slices.SortFunc(pairs, func(a, b [2]int32) int {
		if c := cmp.Compare(a[0], b[0]); c != 0 {
			return c
		}

		return cmp.Compare(a[1], b[1])
	})
	pairs = slices.Compact(pairs)

	out = make([]int32, n+1)
	adj = make([]int32, len(pairs))

	for i, p := range pairs {
		out[p[0]+1]++
		adj[i] = p[1]
	}

	for i := range n {
		out[i+1] += out[i]
	}

	return out, adj
}

// versions numbers the table and temp nodes of each name 1, 2, 3… in
// index order and keys them by kind, name and version.
func (l *linker) versions(g *Graph) {
	count := make(map[nameKey]uint16)

	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Kind != KindTable && n.Kind != KindTemp {
			continue
		}

		k := nameKey{temp: n.Kind == KindTemp, name: l.strs.list[n.Name]}
		count[k]++
		n.Version = count[k]
		n.Key = newHasher(byte(n.Kind)).str(k.name).int(int(n.Version)).sum()
	}
}

// results names each result node: <Result> for the last query, <Result
// N> for the others, and keys it by its box.
func (l *linker) results(g *Graph) {
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Kind != KindResult {
			continue
		}

		name := "<Result " + strconv.Itoa(int(n.Stmt)) + ">"
		if i32(i) == l.lastResult {
			name = "<Result>"
		}

		n.Name = l.strs.id(name)
		n.Key = newHasher(byte(KindResult)).u64(l.boxOf(g, i)).sum()
	}
}

// boxOf is the key of the box that feeds result node i.
func (l *linker) boxOf(g *Graph, i int) uint64 {
	for s := i - 1; s >= 0; s-- {
		for _, d := range g.Edges(s) {
			if int(d) == i {
				if p := g.Nodes[s].Parent; p >= 0 {
					return g.Nodes[p].Key
				}

				return g.Nodes[s].Key
			}
		}
	}

	return 0
}

// positions turns every byte offset into an editor position.
func (l *linker) positions(g *Graph, places, framePl []place) {
	stmts := make([]lsp.StatementInfo, len(l.ins))
	for i, in := range l.ins {
		stmts[i] = in.st
	}

	pos := make([]Pos, len(g.Nodes)+len(g.Frames))
	reqs := make([]posReq, 0, len(pos)+3)

	for i, p := range append(places, framePl...) {
		reqs = append(reqs, posReq{in: p.in, off: p.off, dst: &pos[i]})
	}

	for _, n := range []struct {
		p   place
		dst *Pos
	}{{l.firstDyn, &g.Notes.FirstDynamic}, {l.firstBad, &g.Notes.FirstUnparsed}, {l.cutAt, &g.Notes.CutAt}} {
		if n.p.in >= 0 {
			reqs = append(reqs, posReq{in: n.p.in, off: n.p.off, dst: n.dst})
		}
	}

	resolvePositions(stmts, reqs)

	for i := range g.Nodes {
		g.Nodes[i].Line, g.Nodes[i].Column = pos[i].Line, pos[i].Column
	}

	for i := range g.Frames {
		p := pos[len(g.Nodes)+i]
		g.Frames[i].Line, g.Frames[i].Column = p.Line, p.Column
	}
}
