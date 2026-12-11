package lineage

// openFrame is a frame or lane of the current input that the unit being
// emitted sits in (or did, until the next unit leaves it).
type openFrame struct {
	local  int32 // facts.frames index
	fact   *frameFact
	in     int32
	global int32 // index in Graph.Frames once materialized; -1 before
	mark   int   // journal length at entry
	// A laned frame's lane finals: for each name written in a lane, the
	// version current when that lane ended, in lane order.
	finals map[nameKey]laneFinals
	order  []nameKey
	loop   *loopCtx
}

// laneFinals counts every lane that wrote a name. A constant assignment
// counts as a write but contributes no version node.
type laneFinals struct {
	writes int
	ids    []int32
}

// undo restores cur[key] when a lane rolls back.
type undo struct {
	key   nameKey
	prev  int32
	had   bool
	local bool
}

// loopCtx is what one open loop reads and writes, by name. Units are
// ordered as emitted, which is the order they run in one iteration (an
// UNTIL condition after the body, a WHILE condition before it).
type loopCtx struct {
	writes map[string]int // name → the first unit writing it
	reads  []loopRead
}

type loopRead struct {
	box   int32
	key   string // the name, or a variable's loopKey
	name  string // as LoopRead shows it
	order int
}

// loopKey keeps a variable apart from a table of its name in a loop's
// writes and reads.
func loopKey(k nameKey) string { return "\x00var " + k.name }

// frameKey counts frames of one kind, label and text, for stable keys.
type frameKey struct {
	kind        FrameKind
	label, text string
}

// set makes id the current version of key, journaled so a lane can roll
// it back.
func (l *linker) set(key nameKey, id int32) {
	prev, had := l.cur[key]
	l.journal = append(l.journal, undo{key: key, prev: prev, had: had})
	l.cur[key] = id
}

// moveTo leaves the open frames that are not ancestors of local (in
// facts f of input in) and enters the missing ones, outermost first;
// local -1 leaves them all.
func (l *linker) moveTo(in int32, f *facts, local int32) {
	var path []int32

	for p := local; p >= 0; p = f.frames[p].parent {
		path = append(path, p)
	}

	k := 0
	for k < len(l.open) && k < len(path) && l.open[k].local == path[len(path)-1-k] {
		k++
	}

	for len(l.open) > k && !l.done {
		l.leave()
	}

	for i := len(path) - 1 - k; i >= 0 && !l.done; i-- {
		fr := &f.frames[path[i]]
		o := openFrame{local: path[i], fact: fr, in: in, global: -1, mark: len(l.journal)}

		switch {
		case fr.kind.laned():
			o.finals = make(map[nameKey]laneFinals)
		case fr.kind == FrameLoop:
			o.loop = &loopCtx{writes: make(map[string]int)}
		}

		l.open = append(l.open, o)
	}
}

// leave closes the innermost open frame.
func (l *linker) leave() {
	top := l.open[len(l.open)-1]
	l.open = l.open[:len(l.open)-1]

	switch {
	case top.fact.kind == FrameLane:
		l.leaveLane(top)
	case top.fact.kind.laned():
		l.merge(top)
	case top.loop != nil:
		l.closeLoop(top.loop)
		if top.fact.loopVar != "" {
			l.exitVar(varKey(top.fact.loopVar))
		}
	}
}

// leaveLane hands the lane's final versions to its laned frame and rolls
// the current versions back to the frame's entry, where the next lane
// starts.
func (l *linker) leaveLane(lane openFrame) {
	parent := &l.open[len(l.open)-1]
	seen := map[nameKey]bool{}

	for _, u := range l.journal[lane.mark:] {
		if u.local || seen[u.key] {
			continue
		}

		seen[u.key] = true

		final, exists := parent.finals[u.key]
		if !exists {
			parent.order = append(parent.order, u.key)
		}

		// A variable the lane ended with a constant has no final version.
		if id, ok := l.cur[u.key]; ok {
			final.ids = append(final.ids, id)
		}

		final.writes++
		parent.finals[u.key] = final
	}

	for i := len(l.journal) - 1; i >= lane.mark; i-- {
		u := l.journal[i]
		if u.local {
			continue
		}

		if u.had {
			l.cur[u.key] = u.prev
		} else {
			delete(l.cur, u.key)
		}
	}

	l.journal = l.journal[:lane.mark]
}

// merge ends a laned frame. When every way through the frame writes a
// name, one lane's write gives the frame's version, and several lanes'
// writes get one merged version. When some way does not write it, the
// version from before the frame (if any) is one more final: either may
// be current after the frame. A lane's final version that nothing in its
// lane read merges into the merged version; one that its lane read, and
// the version from before the frame, keep their nodes and get a version
// edge into it (merging them could close a cycle or lose their source).
func (l *linker) merge(fr openFrame) {
	for _, key := range fr.order {
		final := fr.finals[key]
		finals := final.ids

		if pre, ok := l.cur[key]; ok && final.writes < int(fr.fact.paths) {
			finals = append(finals, pre)
		}

		switch len(finals) {
		case 0: // every path replaced the value with a constant
			l.forget(key)

			continue
		case 1:
			l.set(key, finals[0])

			continue
		}

		if len(l.nodes)+1 > MaxNodes || len(l.edges)+len(finals) > MaxEdges {
			l.cutFrame(fr, CutNodes, len(l.edges)+len(finals) > MaxEdges)

			return
		}

		var n Node

		switch {
		case key.variable: // named as its first lane's version is
			f := &l.nodes[finals[0]]
			n = Node{Kind: KindVar, Flags: f.Flags & FlagBlock, Name: f.Name, Parent: -1}
		case key.temp:
			n = Node{Kind: KindTemp, Name: l.strs.id(key.name), Parent: -1}
		default:
			n = Node{Kind: KindTable, Flags: FlagWritten, Name: l.strs.id(key.name), Parent: -1}
		}

		e := l.add(n, l.at[finals[0]])
		l.mergedIn[e] = fr.global // placed outside this frame

		for k, t := range finals {
			if k < len(final.ids) && l.outDeg[t] == 0 {
				l.alias[t] = e
			} else {
				l.edge(t, e)
			}
		}

		l.set(key, e)
	}
}

// cutFrame stops the build when a merge does not fit the caps.
func (l *linker) cutFrame(fr openFrame, c Cut, edges bool) {
	if edges {
		c = CutEdges
	}

	l.notes.Cut, l.notes.CutStmt = c, l.base+fr.fact.seq
	l.cutAt = place{in: fr.in, off: fr.fact.offset}
	l.done = true
}

// closeLoop marks each box that read, in this loop, a name the loop
// writes, when no write of it comes before the read in the loop body
// (the read's own unit counts as after): the read sees the previous
// iteration's version (↻).
func (l *linker) closeLoop(lc *loopCtx) {
	for _, r := range lc.reads {
		if first, ok := lc.writes[r.key]; !ok || first < r.order {
			continue
		}

		l.nodes[r.box].Flags |= FlagLoop

		name := l.strs.id(r.name)
		if k := [2]int32{r.box, i32(int(name))}; !l.loopSeen[k] {
			l.loopSeen[k] = true
			l.loopReads = append(l.loopReads, LoopRead{Box: r.box, Name: name})
		}
	}
}

// recordLoop records a unit's reads and writes, its variables' uses (vu)
// and versions included, in every open loop.
func (l *linker) recordLoop(box int32, u *unit, vu *varUses) {
	l.emitted++

	for i := range l.open {
		lc := l.open[i].loop
		if lc == nil {
			continue
		}

		read := func(key, name string) {
			lc.reads = append(lc.reads, loopRead{box: box, key: key, name: name, order: l.emitted})
		}

		write := func(key string) {
			if _, ok := lc.writes[key]; !ok {
				lc.writes[key] = l.emitted
			}
		}

		for _, r := range u.reads {
			read(r.name, r.name)
		}

		for c := range u.ctes {
			for _, r := range u.ctes[c].reads {
				read(r.name, r.name)
			}
		}

		for _, k := range vu.keys {
			read(loopKey(k), l.strs.list[l.nodes[l.cur[k]].Name])
		}

		if u.target.name != "" {
			write(u.target.name)
		}

		for _, v := range u.vars {
			write(loopKey(varKey(v.name)))
		}
	}
}

// materialize appends the frames of the open path that no box has used
// yet, outermost first, and sets curFrame to the innermost; false when
// that would pass MaxFrames.
func (l *linker) materialize(in int32) bool {
	need := 0

	for i := range l.open {
		if l.open[i].global < 0 && l.open[i].fact.kind != FrameLane {
			need++
		}
	}

	if l.nonLane+need > MaxFrames {
		return false
	}

	l.curFrame = -1

	for i := range l.open {
		o := &l.open[i]
		if o.global < 0 {
			o.global = l.newFrame(o.fact, in, l.curFrame)
		}

		l.curFrame = o.global
	}

	return true
}

// newFrame appends one frame or lane under parent.
func (l *linker) newFrame(f *frameFact, in, parent int32) int32 {
	var key uint64

	if f.kind == FrameLane {
		key = newHasher(byte(FrameLane)).u64(l.frames[parent].Key).int(int(f.branch)).sum()
	} else {
		l.nonLane++

		fk := frameKey{kind: f.kind, label: f.label, text: f.text}
		ord := l.frameOrd[fk]
		l.frameOrd[fk] = ord + 1
		key = newHasher(byte(f.kind)).str(f.label).str(f.text).int(ord).sum()
	}

	var flags FrameFlags
	if f.cut {
		flags = FrameCut
	}

	l.frames = append(l.frames, Frame{
		Key: key, Label: l.strs.id(f.label), Text: l.strs.id(f.text), Kind: f.kind, Flags: flags, Parent: parent,
	})
	l.framePl = append(l.framePl, place{in: in, off: f.offset})

	return i32(len(l.frames) - 1)
}

// loops renumbers the loop reads after compaction.
func (l *linker) loops(renum []int32) []LoopRead {
	out := make([]LoopRead, 0, len(l.loopReads))

	for _, lr := range l.loopReads {
		if b := renum[lr.Box]; b >= 0 {
			out = append(out, LoopRead{Box: b, Name: lr.Name})
		}
	}

	return out
}

// assignFrames puts each table, temp and result node in the innermost
// frame that holds every box it touches, lifted out of a laned frame:
// a node sits in one lane or outside the frame, never between lanes.
func (l *linker) assignFrames(g *Graph, renum []int32) {
	m := meets{g: g, f: make([]int32, len(g.Nodes))}

	for i := range m.f {
		m.f[i] = unsetFrame
	}

	// A merged version belongs to the whole laned frame it merges.
	for e, fr := range l.mergedIn {
		if i := renum[e]; i >= 0 && fr >= 0 {
			m.meet(int(i), fr)
		}
	}

	for u := range g.Nodes {
		for _, v := range g.Edges(u) {
			switch {
			case boxLike(&g.Nodes[u]) && !boxLike(&g.Nodes[v]):
				m.meet(int(v), g.Nodes[u].Frame)
			case boxLike(&g.Nodes[v]) && !boxLike(&g.Nodes[u]):
				m.meet(u, g.Nodes[v].Frame)
			}
		}
	}

	m.versionEdges()

	for i := range g.Nodes {
		if !boxLike(&g.Nodes[i]) {
			g.Nodes[i].Frame = m.place(i)
		}
	}
}

// unsetFrame marks a node no box touches yet.
const unsetFrame = -2

// boxLike reports a node drawn inside a statement's box: the box, or a
// CTE, more or final node.
func boxLike(n *Node) bool { return n.Kind == KindBox || n.Kind == KindDynamic || n.Parent >= 0 }

// meets accumulates, per node, the lowest common frame of the boxes it
// touches.
type meets struct {
	g *Graph
	f []int32
}

func (m *meets) meet(i int, fr int32) {
	if m.f[i] == unsetFrame {
		m.f[i] = fr
	} else {
		m.f[i] = lca(m.g.Frames, m.f[i], fr)
	}
}

// versionEdges: a version edge (a lane's version into the merged one)
// joins the merged node to the lane, so it lands outside the laned
// frame. The source comes first in index order, so its frame is final
// by the time its edges are read.
func (m *meets) versionEdges() {
	for u := range m.g.Nodes {
		if boxLike(&m.g.Nodes[u]) || m.f[u] == unsetFrame {
			continue
		}

		for _, v := range m.g.Edges(u) {
			if !boxLike(&m.g.Nodes[v]) {
				m.meet(int(v), m.f[u])
			}
		}
	}
}

// place is node i's frame: the top level when no box touches it, else
// placeNode's choice.
func (m *meets) place(i int) int32 {
	if m.f[i] == unsetFrame {
		return -1
	}

	return placeNode(m.g.Frames, &m.g.Nodes[i], m.f[i])
}

// placeNode decides the frame of a table, temp, merged or result node
// n, given common, the innermost frame holding every box it touches (-1
// for the top level). The rule: that frame, lifted out of an IF, CASE
// or BEGIN frame so the node never sits between lanes; a table read in
// one lane only sits in that lane. This is the one place to change to
// keep source tables (KindTable without FlagWritten) outside frames.
func placeNode(frames []Frame, _ *Node, common int32) int32 {
	if common >= 0 && frames[common].Kind.laned() {
		return frames[common].Parent
	}

	return common
}

// lca is the lowest common ancestor of frames a and b; -1 is the top
// level.
func lca(frames []Frame, a, b int32) int32 {
	depth := func(x int32) int {
		d := 0
		for ; x >= 0; x = frames[x].Parent {
			d++
		}

		return d
	}

	da, db := depth(a), depth(b)

	for ; da > db; da-- {
		a = frames[a].Parent
	}

	for ; db > da; db-- {
		b = frames[b].Parent
	}

	for a != b {
		a, b = frames[a].Parent, frames[b].Parent
	}

	return a
}
