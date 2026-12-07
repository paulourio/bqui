package dag

import (
	"cmp"
	"slices"
)

// sweeps is the number of alternating barycenter sweeps per level, the
// Execution graph's value.
const sweeps = 12

// Segment is one edge for Crossings: the source's layer and the orders of
// both ends.
type Segment struct{ Layer, A, B int32 }

// Crossings counts pairs of segments with the same Layer whose ends are in
// opposite orders, (A_i−A_j)(B_i−B_j) < 0: the measure the ordering
// minimises. O(n log n).
func Crossings(segs []Segment) int {
	return countCrossings(slices.Clone(segs), make([]int32, 2*len(segs)))
}

// countCrossings sorts segs in place and uses buf (at least 2·len(segs))
// as scratch.
func countCrossings(segs []Segment, buf []int32) int {
	slices.SortFunc(segs, func(x, y Segment) int {
		if c := cmp.Compare(x.Layer, y.Layer); c != 0 {
			return c
		}

		if c := cmp.Compare(x.A, y.A); c != 0 {
			return c
		}

		return cmp.Compare(x.B, y.B)
	})

	total := 0

	for lo := 0; lo < len(segs); {
		hi := lo + 1
		for hi < len(segs) && segs[hi].Layer == segs[lo].Layer {
			hi++
		}

		bs, tmp := buf[:hi-lo], buf[len(segs):len(segs)+hi-lo]
		for i := range bs {
			bs[i] = segs[lo+i].B
		}

		total += inversions(bs, tmp)
		lo = hi
	}

	return total
}

// inversions counts pairs i < j with a[i] > a[j] by a bottom-up merge
// sort of a, using tmp (len(a)) as scratch.
func inversions(a, tmp []int32) int {
	n, total := len(a), 0

	for width := 1; width < n; width *= 2 {
		for lo := 0; lo < n-width; lo += 2 * width {
			mid, hi := lo+width, min(lo+2*width, n)
			total += merge(a[lo:mid], a[mid:hi], tmp[lo:hi])
			copy(a[lo:hi], tmp[lo:hi])
		}
	}

	return total
}

// merge merges sorted l and r into out and counts the pairs with an
// element of l strictly greater than one of r.
func merge(l, r, out []int32) int {
	i, j, k, total := 0, 0, 0, 0

	for i < len(l) && j < len(r) {
		if r[j] < l[i] {
			out[k] = r[j]
			total += len(l) - i
			j++
		} else {
			out[k] = l[i]
			i++
		}

		k++
	}

	k += copy(out[k:], l[i:])
	copy(out[k:], r[j:])

	return total
}

// ordering is one level's layering and order: members (local indices) in
// layer-major order, with layer j holding lay[lstart[j]:lstart[j+1]].
type ordering struct {
	lay, lstart []int32
	crossings   int
}

// orderer holds the scratch of orderLevel, sized for the largest level.
type orderer struct {
	layer, pos, state, stack, next []int32
	predOff, pred, succOff, succ   []int32
	best                           []int32
	items                          []baryItem
	lay, lstart                    []int32
	// tight marks the level's members with Tight (empty: none), set by
	// the placer before order.
	tight []bool

	// Crossings scratch. The small path's is sized at once; the counting
	// path's is allocated on its first use, so that layouts whose levels
	// all come from the cache never pay for it.
	segs                           []Segment
	segBuf                         []int32
	maxK, maxE                     int
	cnt, ka, kb, byB, byA, bs, tmp []int32
}

type baryItem struct {
	bary float64
	m    int32
}

func newOrderer(maxK, maxE int) *orderer {
	return &orderer{
		layer: make([]int32, maxK), pos: make([]int32, maxK), state: make([]int32, maxK),
		stack: make([]int32, maxK), next: make([]int32, maxK),
		predOff: make([]int32, maxK+1), pred: make([]int32, maxE),
		succOff: make([]int32, maxK+1), succ: make([]int32, maxE),
		best: make([]int32, maxK), items: make([]baryItem, maxK),
		lay: make([]int32, maxK), lstart: make([]int32, maxK+1),
		segs: make([]Segment, min(maxE, smallLevel)), segBuf: make([]int32, 2*min(maxE, smallLevel)),
		maxK: maxK, maxE: maxE,
	}
}

// trivial reports whether a level is one layer in index order, without
// ordering work: lanes, fewer than two members, or no edges.
func trivial(k, e int, f Flags) bool { return f&Lanes != 0 || k < 2 || e == 0 }

// trivialOrder writes the one-layer ordering of k members into o's buffers.
func (o *orderer) trivialOrder(k int) ordering {
	lay := o.lay[:k]
	for i := range lay {
		lay[i] = i32(i)
	}

	ls := o.lstart[:2]
	ls[0], ls[1] = 0, i32(k)

	return ordering{lay: lay, lstart: ls}
}

// order layers and orders a level of k members whose edges are the local
// pairs in edges. The result aliases o's buffers until the next call.
// Pure function of (k, edges); lanes and trivial levels go through
// trivialOrder instead.
func (o *orderer) order(k int, edges []int32) ordering {
	o.adjacency(k, edges)
	nl := o.assignLayers(k)
	o.tighten(k)
	o.bucket(k, nl)

	lay, ls := o.lay[:k], o.lstart[:nl+1]
	best := o.best[:k]
	copy(best, lay)
	bestX := o.crossings(k, edges)

	// A sweep keeps an ordering only when it has strictly fewer crossings,
	// so none can improve on zero.
	for s := 0; s < sweeps && bestX > 0; s++ {
		if s%2 == 0 {
			for j := 1; j < nl; j++ {
				o.sortLayer(j, o.predOff, o.pred, -1)
			}
		} else {
			for j := nl - 2; j >= 0; j-- {
				o.sortLayer(j, o.succOff, o.succ, +1)
			}
		}

		if x := o.crossings(k, edges); x < bestX {
			copy(best, lay)
			bestX = x
		}
	}

	copy(lay, best)
	o.refreshPos(0, nl)

	return ordering{lay: lay, lstart: ls, crossings: bestX}
}

// adjacency builds predecessor and successor lists in edge order.
func (o *orderer) adjacency(k int, edges []int32) {
	po, so := o.predOff[:k+1], o.succOff[:k+1]
	clear(po)
	clear(so)

	for i := 0; i < len(edges); i += 2 {
		so[edges[i]+1]++
		po[edges[i+1]+1]++
	}

	for i := range k {
		po[i+1] += po[i]
		so[i+1] += so[i]
	}

	pf, sf := o.next[:k], o.state[:k] // fill cursors, reset before use below
	clear(pf)
	clear(sf)

	for i := 0; i < len(edges); i += 2 {
		u, v := edges[i], edges[i+1]
		o.succ[so[u]+sf[u]] = v
		sf[u]++
		o.pred[po[v]+pf[v]] = u
		pf[v]++
	}
}

// assignLayers puts each member one layer after its deepest predecessor,
// by an iterative depth-first search in member order. An edge to a member
// still on the stack closes a cycle and is ignored. It returns the number
// of layers.
func (o *orderer) assignLayers(k int) int {
	layer, state, stack, next := o.layer[:k], o.state[:k], o.stack[:k], o.next[:k]
	clear(layer)
	clear(state)

	nl := 0

	for root := range k {
		if state[root] != 0 {
			continue
		}

		top := 0
		stack[0], next[root], state[root] = i32(root), o.predOff[root], 1

		for top >= 0 {
			m := stack[top]
			if next[m] < o.predOff[m+1] {
				p := o.pred[next[m]]
				next[m]++

				switch state[p] {
				case 0:
					top++
					stack[top], next[p], state[p] = p, o.predOff[p], 1
				case 2:
					layer[m] = max(layer[m], layer[p]+1)
				}

				continue
			}

			state[m] = 2
			nl = max(nl, int(layer[m])+1)

			if top--; top >= 0 {
				up := stack[top]
				layer[up] = max(layer[up], layer[m]+1)
			}
		}
	}

	return nl
}

// tighten moves each Tight member without predecessors to one layer
// before its earliest successor. Nothing depends on a source's layer, so
// no other layer moves; every successor is at least one layer down, so
// the layer stays in range.
func (o *orderer) tighten(k int) {
	if len(o.tight) < k {
		return
	}

	for m := range k {
		lo, hi := o.succOff[m], o.succOff[m+1]
		if !o.tight[m] || o.predOff[m] != o.predOff[m+1] || lo == hi {
			continue
		}

		first := o.layer[o.succ[lo]]
		for _, s := range o.succ[lo+1 : hi] {
			first = min(first, o.layer[s])
		}

		o.layer[m] = first - 1
	}
}

// bucket sorts members by layer, ascending index within a layer, and sets
// each member's position.
func (o *orderer) bucket(k, nl int) {
	ls := o.lstart[:nl+1]
	clear(ls)

	for _, l := range o.layer[:k] {
		ls[l+1]++
	}

	for j := range nl {
		ls[j+1] += ls[j]
	}

	fill := o.next[:nl]
	clear(fill)

	for m, l := range o.layer[:k] {
		o.lay[ls[l]+fill[l]] = i32(m)
		fill[l]++
	}

	o.refreshPos(0, nl)
}

// refreshPos sets pos for every member of layers lo..hi-1.
func (o *orderer) refreshPos(lo, hi int) {
	for j := lo; j < hi; j++ {
		for i, m := range o.lay[o.lstart[j]:o.lstart[j+1]] {
			o.pos[m] = i32(i)
		}
	}
}

// sortLayer sorts layer j by the mean position of each member's
// neighbours in layer j+dir; a member with none keeps its index.
func (o *orderer) sortLayer(j int, off, adj []int32, dir int) {
	row := o.lay[o.lstart[j]:o.lstart[j+1]]
	items := o.items[:len(row)]
	ref := i32(j + dir)

	for i, m := range row {
		sum, n := 0.0, 0

		for _, nb := range adj[off[m]:off[m+1]] {
			if o.layer[nb] == ref {
				sum += float64(o.pos[nb])
				n++
			}
		}

		bary := float64(i)
		if n > 0 {
			bary = sum / float64(n)
		}

		items[i] = baryItem{bary, m}
	}

	slices.SortStableFunc(items, func(a, b baryItem) int { return cmp.Compare(a.bary, b.bary) })

	for i, it := range items {
		row[i] = it.m
	}

	o.refreshPos(j, j+1)
}

// smallLevel is the edge count up to which crossings sorts segments
// with a comparison sort; above it, two counting sorts win.
const smallLevel = 64

// crossings counts the current ordering's crossings over all edges, as
// Crossings would for the segments (layer[u], pos[u], pos[v]).
func (o *orderer) crossings(k int, edges []int32) int {
	e := len(edges) / 2
	if e <= smallLevel {
		segs := o.segs[:e]
		for i := range segs {
			u, v := edges[2*i], edges[2*i+1]
			segs[i] = Segment{Layer: o.layer[u], A: o.pos[u], B: o.pos[v]}
		}

		return countCrossings(segs, o.segBuf)
	}

	return o.countingCrossings(k, edges)
}

// countingCrossings counts crossings in O(e + k + e log e). Each edge's
// keys are the source's index in lay (layer, then order) and the
// target's order. Two stable counting sorts order the edges by both
// keys, and each layer's run of target orders then has as many
// inversions as the layer has crossings.
func (o *orderer) countingCrossings(k int, edges []int32) int {
	e := len(edges) / 2
	if o.cnt == nil {
		o.cnt, o.ka, o.kb = make([]int32, o.maxK+1), make([]int32, o.maxE), make([]int32, o.maxE)
		o.byB, o.byA, o.bs, o.tmp = make([]int32, o.maxE), make([]int32, o.maxE), make([]int32, o.maxE), make([]int32, o.maxE)
	}

	cnt, ka, kb, byB, byA := o.cnt[:k+1], o.ka[:e], o.kb[:e], o.byB[:e], o.byA[:e]

	for i := range e {
		u := edges[2*i]
		ka[i] = o.lstart[o.layer[u]] + o.pos[u]
		kb[i] = o.pos[edges[2*i+1]]
	}

	bs := o.bs[:e]

	if inOrder(ka, kb) {
		for i := range byA {
			byA[i] = i32(i)
		}

		copy(bs, kb)
	} else {
		countingSort(cnt, kb, nil, byB)
		countingSort(cnt, ka, byB, byA)

		for t, i := range byA {
			bs[t] = kb[i]
		}
	}

	total, j := 0, 0

	for lo := 0; lo < e; {
		for ka[byA[lo]] >= o.lstart[j+1] {
			j++
		}

		hi := lo + 1
		for hi < e && ka[byA[hi]] < o.lstart[j+1] {
			hi++
		}

		total += inversions(bs[lo:hi], o.tmp[lo:hi])
		lo = hi
	}

	return total
}

// inOrder reports whether the edges are already sorted by (ka, kb), as
// in a chain or a star listed in order, so that the sorts can be skipped.
func inOrder(ka, kb []int32) bool {
	for i := 1; i < len(ka); i++ {
		if ka[i] < ka[i-1] || ka[i] == ka[i-1] && kb[i] < kb[i-1] {
			return false
		}
	}

	return true
}

// countingSort writes to out the indices of order (or 0…len(key)-1 when
// order is nil), stably sorted by key; keys are in [0, len(cnt)-1).
func countingSort(cnt, key, order, out []int32) {
	clear(cnt)

	for _, v := range key {
		cnt[v+1]++
	}

	for b := range len(cnt) - 1 {
		cnt[b+1] += cnt[b]
	}

	if order == nil {
		for i, v := range key {
			out[cnt[v]] = i32(i)
			cnt[v]++
		}

		return
	}

	for _, i := range order {
		v := key[i]
		out[cnt[v]] = i
		cnt[v]++
	}
}
