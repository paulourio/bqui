package lineage

import (
	"slices"
	"sort"
	"strconv"
)

// layout numbers a unit's items in source order: each CTE's node then
// its reads, then the reads of the box (or of its final query). A unit
// drawn under a budget keeps a prefix of its items and folds the rest.
type layout struct {
	start []int // item index of CTE i's node
	final int   // item index of the box's first read
	total int
}

func layoutOf(u *unit) layout {
	lo := layout{start: make([]int, len(u.ctes))}

	n := 0
	for i := range u.ctes {
		lo.start[i] = n
		n += 1 + len(u.ctes[i].reads)
	}

	lo.final = n
	lo.total = n + len(u.reads)

	return lo
}

// cteShown reports whether CTE i gets its own node when the first keep
// items are drawn.
func (lo *layout) cteShown(i, keep int) bool { return i < MaxCTEs && lo.start[i] < keep }

// readShown reports whether read k of CTE i (i < 0: of the box) gets an
// edge from its table when the first keep items are drawn; past
// MaxReadsPerBox reads, or past keep, it folds into "+N more tables".
func (lo *layout) readShown(i, k, keep int) bool {
	item, before := lo.final+k, lo.final-len(lo.start)+k
	if i >= 0 {
		item, before = lo.start[i]+1+k, lo.start[i]-i+k
	}

	return before < MaxReadsPerBox && item < keep
}

// itemOffset is where item k starts in the unit's statement text.
func (lo *layout) itemOffset(u *unit, k int) int32 {
	if k >= lo.final {
		return u.reads[k-lo.final].offset
	}

	i := sort.Search(len(lo.start), func(i int) bool { return lo.start[i] > k }) - 1

	if k == lo.start[i] {
		return u.ctes[i].offset
	}

	return u.ctes[i].reads[k-lo.start[i]-1].offset
}

// moreSink is the folded CTEs' node, as a sink of folded reads.
const moreSink = -2

// cost is the exact number of nodes and edges the unit adds when its
// first keep items are drawn, its variables' versions and uses (vu)
// included.
func (l *linker) cost(u *unit, lo *layout, keep int, vu *varUses) (nodes, edges int) {
	nodes = 1 // the box

	if u.hasWith {
		nodes++ // the final query
	}

	nodes, edges = nodes+len(u.vars), edges+len(u.vars)
	edges += vu.edges(func(i int) bool { return lo.cteShown(i, keep) })

	if u.query {
		nodes, edges = nodes+1, edges+1
	}

	if u.target.name != "" {
		nodes, edges = nodes+1, edges+1

		if u.inPlace {
			edges++ // from the version it modifies, at most
		}
	}

	c := counter{l: l, fresh: make(map[nameKey]bool), sinks: make(map[int]bool)}
	foldedCTE := false

	for i := range u.ctes {
		sink := i
		if !lo.cteShown(i, keep) {
			sink, foldedCTE = moreSink, true
		} else {
			nodes++
		}

		for k, r := range u.ctes[i].reads {
			c.read(r, lo.readShown(i, k, keep), sink)
		}

		for _, j := range u.ctes[i].deps {
			if lo.cteShown(i, keep) || lo.cteShown(int(j), keep) {
				edges++ // two folded CTEs share one node: no edge
			}
		}
	}

	for k, r := range u.reads {
		c.read(r, lo.readShown(-1, k, keep), -1)
	}

	edges += len(u.finalDeps) + c.edges
	nodes += c.nodes

	if foldedCTE {
		nodes++
	}

	if c.folded > 0 {
		nodes, edges = nodes+1, edges+len(c.sinks)
	}

	return nodes, edges
}

// counter counts the nodes and edges a unit's reads add.
type counter struct {
	l      *linker
	fresh  map[nameKey]bool // tables this unit would add
	sinks  map[int]bool     // sinks of folded reads
	nodes  int
	edges  int
	folded int
}

func (c *counter) read(r ref, shown bool, sink int) {
	if !shown {
		c.folded++
		c.sinks[sink] = true

		return
	}

	c.edges++

	if key, isNew := c.l.wouldAdd(r); isNew && !c.fresh[key] {
		c.fresh[key] = true
		c.nodes++
	}
}

// wouldAdd reports whether read would add a node for r, and its key.
func (l *linker) wouldAdd(r ref) (nameKey, bool) {
	tk := nameKey{temp: true, name: r.name}

	if _, ok := l.cur[tk]; ok && (r.session || !r.qualified) {
		return tk, false
	}

	if r.session {
		return tk, true
	}

	k := nameKey{name: r.name}
	_, ok := l.cur[k]

	return k, !ok
}

// fits reports whether n nodes and e edges fit the caps, and which cap
// they cross when they do not.
func (l *linker) fits(n, e int) Cut {
	switch {
	case len(l.nodes)+n > MaxNodes:
		return CutNodes
	case len(l.edges)+e > MaxEdges:
		return CutEdges
	default:
		return CutNone
	}
}

// fit is the largest number of a unit's items that fits the caps, or -1
// when not even its box, final query, result and written version fit.
func (l *linker) fit(u *unit, lo *layout, vu *varUses) int {
	ok := func(keep int) bool { return l.fits(l.cost(u, lo, keep, vu)) == CutNone }

	// Drawing more items costs more, except that the fold nodes vanish
	// when nothing folds; search below the full count, then step down
	// past any bump.
	keep := sort.Search(lo.total, func(k int) bool { return !ok(k) }) - 1
	for keep >= 0 && !ok(keep) {
		keep--
	}

	return keep
}

// emit adds one unit's nodes and edges; false when a bound stops the
// build at it. When the unit does not fit the caps whole, it draws its
// box, final query, result and written version and as many CTEs and
// reads as fit, in source order, folds the rest, and stops the build
// at the first item left out.
func (l *linker) emit(in, base int32, u *unit) bool {
	if u.drop != "" {
		l.forget(nameKey{temp: true, name: u.drop})

		return true
	}

	if u.exit {
		l.exitScope(u)

		return true
	}

	vu := l.uses(in, u)

	// A unit kept only for its variables draws when it uses a traced one;
	// otherwise what it assigns now holds a constant.
	if !u.draws() && vu.empty() {
		if u.scoped {
			l.enterScope(u)
		}

		l.endVars(u)

		return true
	}

	num := base + u.seq
	lo := layoutOf(u)
	keep := lo.total
	c := l.fits(l.cost(u, &lo, keep, &vu))

	if c != CutNone {
		if keep = l.fit(u, &lo, &vu); keep < 0 {
			return l.stop(c, in, u.offset, num)
		}
	}

	if !l.materialize(in) {
		return l.stop(CutFrames, in, u.offset, num)
	}

	if u.scoped {
		l.enterScope(u)
	}

	l.draw(in, num, u, &lo, keep, &vu)

	if c != CutNone {
		return l.stop(c, in, lo.itemOffset(u, keep), num)
	}

	return true
}

// stop ends the build at offset off of input in, in statement num.
func (l *linker) stop(c Cut, in, off, num int32) bool {
	l.notes.Cut, l.notes.CutStmt = c, num
	l.cutAt = place{in: in, off: off}
	l.done = true

	return false
}

// folds collects a unit's reads that fold into "+N more tables".
type folds struct {
	n     int
	sinks []int // CTE index, -1 for the box, moreSink; in first-seen order
	at    int32 // the first folded read
}

func (f *folds) add(sink int, at int32) {
	if f.n == 0 {
		f.at = at
	}

	f.n++

	if !slices.Contains(f.sinks, sink) {
		f.sinks = append(f.sinks, sink)
	}
}

// draw adds a unit's nodes and edges, its first keep items drawn, with
// its variables' uses (vu) and versions.
func (l *linker) draw(in, num int32, u *unit, lo *layout, keep int, vu *varUses) {
	// Reads first, so that every edge points forward.
	cteReads, boxReads, fold := l.drawReads(in, u, lo, keep)

	moreTables := int32(-1)
	if fold.n > 0 {
		name := "+" + strconv.Itoa(fold.n) + " more tables"
		moreTables = l.add(Node{Kind: KindMoreTables, Name: l.strs.id(name), Parent: -1}, place{in: in, off: fold.at})
	}

	box := l.box(in, num, u)
	out := box

	var cteNode []int32

	if u.hasWith {
		out, cteNode = l.ctes(in, box, u, cteReads, lo, keep)
	}

	for _, src := range boxReads {
		l.edge(src, out)
	}

	if moreTables >= 0 {
		l.nodes[moreTables].Key = newHasher(byte(KindMoreTables)).u64(l.nodes[box].Key).sum()

		for _, s := range fold.sinks {
			switch s {
			case -1:
				l.edge(moreTables, out)
			case moreSink:
				l.edge(moreTables, cteNode[len(cteNode)-1]) // the more node comes last
			default:
				l.edge(moreTables, cteNode[s])
			}
		}
	}

	for _, v := range vu.box {
		l.edge(v, out)
	}

	for i, ids := range vu.ctes {
		for _, v := range ids {
			l.edge(v, cteNode[i]) // the more node for a folded CTE
		}
	}

	if u.target.name != "" {
		l.write(in, u, out)
	}

	for _, v := range u.vars {
		l.writeVar(in, u, v, out)
	}

	if u.query {
		key := newHasher(byte(KindResult)).u64(l.nodes[box].Key).sum()
		r := l.add(Node{Key: key, Kind: KindResult, Stmt: num, Parent: -1}, place{in: in, off: u.offset})
		l.edge(out, r)
		l.lastResult = r
	}

	l.recordLoop(box, u, vu)
}

// drawReads resolves the reads a unit draws, CTE reads before the final
// query's, in source order, so a table's position is its first read;
// the others go to the fold.
func (l *linker) drawReads(in int32, u *unit, lo *layout, keep int) (cteReads [][]int32, boxReads []int32, fold folds) {
	cteReads = make([][]int32, len(u.ctes))

	for i := range u.ctes {
		sink := i
		if !lo.cteShown(i, keep) {
			sink = moreSink
		}

		for k, r := range u.ctes[i].reads {
			if lo.readShown(i, k, keep) {
				cteReads[i] = append(cteReads[i], l.read(in, r))
			} else {
				fold.add(sink, r.offset)
			}
		}
	}

	for k, r := range u.reads {
		if lo.readShown(-1, k, keep) {
			boxReads = append(boxReads, l.read(in, r))
		} else {
			fold.add(-1, r.offset)
		}
	}

	return cteReads, boxReads, fold
}

// ctes adds a box's CTE nodes, the "+N more" node for the folded ones
// and the final query, with their edges. It returns the final query's
// node and each CTE's node, the more node appended last when there is
// one.
func (l *linker) ctes(in, box int32, u *unit, cteReads [][]int32, lo *layout, keep int) (final int32, nodeOf []int32) {
	boxKey := l.nodes[box].Key
	nodeOf = make([]int32, len(u.ctes), len(u.ctes)+1)
	seen := make(map[string]int, len(u.ctes))
	more, folded := int32(-1), 0

	for i := range u.ctes {
		if !lo.cteShown(i, keep) {
			folded++
		}
	}

	for i := range u.ctes {
		c := &u.ctes[i]

		if !lo.cteShown(i, keep) {
			if more < 0 {
				name := "+" + strconv.Itoa(folded) + " more"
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

	final = l.add(Node{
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

	if more >= 0 {
		nodeOf = append(nodeOf, more)
	}

	return final, nodeOf
}
