package lineage

import (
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
// name are different tables, and a script variable is neither (its name
// in lower case: variables are case-insensitive).
type nameKey struct {
	temp     bool
	variable bool
	name     string
}

// boxKey counts boxes of one kind and target, for stable keys.
type boxKey struct {
	kind    NodeKind
	op      Op
	target  string
	sig     string // for a box without target, what it reads first
	dynamic bool
}

// signature tells apart boxes that write nothing (queries, conditions,
// EXPORT DATA): their first CTE's name, else their first read, else
// their label. Adding a query above another one keeps the other's key
// unless both read the same thing first. An edit that changes a box's
// first read changes its own key.
func signature(u *unit) string {
	switch {
	case u.target.name != "":
		return ""
	case len(u.ctes) > 0:
		return "cte " + u.ctes[0].name
	case len(u.reads) > 0:
		return "read " + u.reads[0].name
	default:
		return "label " + u.label
	}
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
	done       bool            // a bound stopped the build
	base       int32           // statements before the current input
	emitted    int             // units emitted so far
	varNames   map[string]bool // lower-cased names of every variable traced so far (vars.go)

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
	shadows   []shadow        // outer variable versions shadowed by block/FOR scopes
}

type shadow struct {
	key  nameKey
	prev int32
	had  bool
	mark int
}

// newLinker starts a graph; feed it the statements in order with input,
// then call finish.
func newLinker() *linker {
	return &linker{
		cur: make(map[nameKey]int32), ordinals: make(map[boxKey]int), lastResult: -1,
		firstDyn: place{in: -1}, firstBad: place{in: -1}, cutAt: place{in: -1},
		frameOrd: make(map[frameKey]int), loopSeen: make(map[[2]int32]bool), curFrame: -1,
		mergedIn: make(map[int32]int32), varNames: make(map[string]bool),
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

	if !u.unknown && u.target.name != "" && !l.isTempTarget(u) && strings.HasSuffix(u.label, " "+u.target.name) {
		flags |= FlagTargetLabel
	}

	bk := boxKey{kind: kind, op: u.op, target: u.target.name, dynamic: u.dynamic, sig: signature(u)}
	if kind == KindDynamic {
		bk = boxKey{kind: kind, target: u.label}
	}

	ord := l.ordinals[bk]
	l.ordinals[bk] = ord + 1

	key := newHasher(byte(kind)).int(int(u.op)).str(bk.target).str(bk.sig).byte(boolByte(u.dynamic)).int(ord).sum()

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

func (l *linker) isTempTarget(u *unit) bool {
	if u.target.name == "" {
		return false
	}

	if u.tempWrite || u.target.session {
		return true
	}

	if u.target.qualified {
		return false
	}

	_, isTemp := l.cur[nameKey{temp: true, name: u.target.name}]

	return isTemp
}

// write adds the version a unit writes.
func (l *linker) write(in int32, u *unit, out int32) {
	t := u.target
	temp := l.isTempTarget(u)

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

func (l *linker) enterScope(u *unit) {
	mark := len(l.journal)
	for _, v := range u.vars {
		key := varKey(v.name)
		prev, had := l.cur[key]
		l.shadows = append(l.shadows, shadow{key: key, prev: prev, had: had, mark: mark})
	}
}

func (l *linker) exitScope(u *unit) {
	for _, v := range slices.Backward(u.vars) {
		l.exitVar(varKey(v.name))
	}
}

func (l *linker) exitVar(key nameKey) {
	if idx := l.popShadow(key); idx >= 0 {
		sh := l.shadows[idx]
		l.shadows = slices.Delete(l.shadows, idx, idx+1)

		for j := sh.mark; j < len(l.journal); j++ {
			if l.journal[j].key == key {
				l.journal[j].local = true
			}
		}

		if sh.had {
			l.cur[key] = sh.prev
		} else {
			delete(l.cur, key)
		}

		return
	}

	l.forget(key)
}

func (l *linker) popShadow(key nameKey) int {
	for i := range slices.Backward(l.shadows) {
		if l.shadows[i].key == key {
			return i
		}
	}

	return -1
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
			if n.Parent >= 0 { // a merge before the box moved it
				n.Parent = renum[l.resolve(n.Parent)]
			}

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
	// Each edge is one integer, its source in the high half, so that a
	// plain integer sort orders the edges by source, then destination.
	pairs := make([]uint64, 0, len(l.edges))

	for _, e := range l.edges {
		s, d := renum[l.resolve(e[0])], renum[l.resolve(e[1])]
		if s != d {
			pairs = append(pairs, uint64(s)<<32|uint64(d)) //nolint:gosec // G115: surviving nodes renumber to 0…n-1
		}
	}

	slices.Sort(pairs)
	pairs = slices.Compact(pairs)

	out = make([]int32, n+1)
	adj = make([]int32, len(pairs))

	for i, p := range pairs {
		out[p>>32+1]++
		adj[i] = int32(p & 0xFFFFFFFF) //nolint:gosec // G115: a node index below n
	}

	for i := range n {
		out[i+1] += out[i]
	}

	return out, adj
}

// versions numbers the table, temp and variable nodes of each name 1,
// 2, 3… in index order and keys them by kind, name and version.
func (l *linker) versions(g *Graph) {
	count := make(map[nameKey]uint16)

	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Kind != KindTable && n.Kind != KindTemp && n.Kind != KindVar {
			continue
		}

		k := nameKey{temp: n.Kind == KindTemp, name: l.strs.list[n.Name]}
		if n.Kind == KindVar {
			k = varKey(k.name)
		}
		count[k]++
		n.Version = count[k]
		n.Key = newHasher(byte(n.Kind)).str(k.name).int(int(n.Version)).sum()
	}
}

// results names each result node: <Result> for the last query, <Result
// N> for the others. Its key, from its box, is set when it is drawn.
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
	}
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
