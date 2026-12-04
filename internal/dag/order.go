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
	segs                           []Segment
	segBuf                         []int32
	lay, lstart                    []int32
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
		segs: make([]Segment, maxE), segBuf: make([]int32, 2*maxE),
		lay: make([]int32, maxK), lstart: make([]int32, maxK+1),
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
	o.bucket(k, nl)

	lay, ls := o.lay[:k], o.lstart[:nl+1]
	best := o.best[:k]
	copy(best, lay)
	bestX := o.crossings(edges)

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

		if x := o.crossings(edges); x < bestX {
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

// crossings counts the current ordering's crossings over all edges.
func (o *orderer) crossings(edges []int32) int {
	segs := o.segs[:len(edges)/2]
	for i := range segs {
		u, v := edges[2*i], edges[2*i+1]
		segs[i] = Segment{Layer: o.layer[u], A: o.pos[u], B: o.pos[v]}
	}

	return countCrossings(segs, o.segBuf)
}
