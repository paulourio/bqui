package lineageview

import (
	"slices"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// Bounds of the view state (see docs/lineage.md, Bounds).
const (
	// MaxExpanded is how many expanded keys one view remembers; expanding
	// one more forgets the oldest.
	MaxExpanded = 1024
	// MaxViews is how many documents keep a view state in one Views; a
	// new one evicts the least recently used.
	MaxViews = 64
)

// View is one surface's state for one document: the magnification, the
// element kept in place across relayouts, the selection and the expanded
// boxes, all by stable key so they survive an edit that renumbers nodes.
type View struct {
	Mag float64
	// Anchor is the key of the element whose screen offset a relayout
	// keeps; AnchorUp is its enclosing group's key, used when the anchor
	// is gone (0 for none). AnchorOff is the anchor's top-left minus the
	// visible area's.
	Anchor, AnchorUp uint64
	AnchorOff        dag.Point
	// PinTop and PinLeft are set when the view showed the drawing's top
	// or left edge: a relayout keeps that edge in view rather than the
	// anchor's offset, so what an edit adds above or left of the anchor
	// is not pushed out of sight.
	PinTop, PinLeft bool
	Selected        uint64
	// Touched is set once the user expands or collapses anything; until
	// then the default expansion applies (DefaultExpanded).
	Touched  bool
	expanded []uint64 // oldest first, at most MaxExpanded
}

// Clone copies v for another goroutine.
func (v *View) Clone() *View {
	if v == nil {
		return nil
	}

	c := *v
	c.expanded = slices.Clone(v.expanded)

	return &c
}

// Expanded reports whether the box with key is expanded.
func (v *View) Expanded(key uint64) bool { return slices.Contains(v.expanded, key) }

// ExpandedCount is how many keys v remembers as expanded.
func (v *View) ExpandedCount() int { return len(v.expanded) }

// Toggle expands or collapses the box with key. The first change takes
// over sc's default expansion, so the defaults do not vanish with it.
func (v *View) Toggle(sc *Scene, key uint64) {
	v.touch(sc)

	if i := slices.Index(v.expanded, key); i >= 0 {
		v.expanded = slices.Delete(v.expanded, i, i+1)

		return
	}

	v.expand(key)
}

// SetExpanded expands or collapses the box with key.
func (v *View) SetExpanded(sc *Scene, key uint64, on bool) {
	if v.Touched && v.Expanded(key) == on {
		return
	}

	v.touch(sc)

	if v.Expanded(key) != on {
		v.Toggle(sc, key)
	}
}

func (v *View) touch(sc *Scene) {
	if v.Touched {
		return
	}

	v.Touched = true

	if sc != nil {
		for _, k := range DefaultExpanded(sc) {
			v.expand(k)
		}
	}
}

// expand adds key, forgetting the oldest key at the cap.
func (v *View) expand(key uint64) {
	if v.Expanded(key) {
		return
	}

	if len(v.expanded) >= MaxExpanded {
		v.expanded = slices.Delete(v.expanded, 0, len(v.expanded)-MaxExpanded+1)
	}

	v.expanded = append(v.expanded, key)
}

// ExpandAll expands sc's boxes in index order, up to MaxExpanded.
func (v *View) ExpandAll(sc *Scene) {
	v.Touched = true
	v.expanded = v.expanded[:0]

	for i := range n32(sc.Len()) {
		if sc.IsBox(i) && len(v.expanded) < MaxExpanded {
			v.expand(sc.Key(i))
		}
	}
}

// CollapseAll collapses every box.
func (v *View) CollapseAll() {
	v.Touched = true
	v.expanded = nil
}

// Collapsed gives the layout's Collapsed input for sc: every box not
// expanded in v. Frames and lanes never collapse.
func (v *View) Collapsed(sc *Scene) []bool {
	out := make([]bool, sc.Len())

	open := make(map[uint64]bool, len(v.expanded)+1)
	for _, k := range v.expanded {
		open[k] = true
	}

	if !v.Touched {
		for _, k := range DefaultExpanded(sc) {
			open[k] = true
		}
	}

	for i := range n32(sc.Len()) {
		out[i] = sc.IsBox(i) && !open[sc.Key(i)]
	}

	return out
}

// DefaultExpanded lists the boxes that start expanded: the box of a
// graph with a single statement box, which would otherwise hide the whole
// graph.
func DefaultExpanded(sc *Scene) []uint64 {
	box := int32(-1)

	for i := range n32(sc.Len()) {
		if n := sc.Node(i); n != nil && (n.Kind == lineage.KindBox || n.Kind == lineage.KindDynamic) {
			if box >= 0 {
				return nil
			}

			box = i
		}
	}

	if box < 0 || !sc.IsBox(box) {
		return nil
	}

	return []uint64{sc.Key(box)}
}

// Views keeps one View per document, at most MaxViews, evicting the
// least recently used. Main thread only.
type Views struct {
	docs  []string // least recently used first
	views map[string]*View
}

// Get returns doc's view, creating it at magnification 1, and marks it
// most recently used.
func (vs *Views) Get(doc string) *View {
	if vs.views == nil {
		vs.views = make(map[string]*View)
	}

	if v, ok := vs.views[doc]; ok {
		i := slices.Index(vs.docs, doc)
		vs.docs = append(slices.Delete(vs.docs, i, i+1), doc)

		return v
	}

	if len(vs.docs) >= MaxViews {
		delete(vs.views, vs.docs[0])
		vs.docs = slices.Delete(vs.docs, 0, 1)
	}

	v := &View{Mag: 1}
	vs.views[doc] = v
	vs.docs = append(vs.docs, doc)

	return v
}

// Has reports whether doc has a view, without touching its order.
func (vs *Views) Has(doc string) bool {
	_, ok := vs.views[doc]

	return ok
}

// Len is how many documents keep a view.
func (vs *Views) Len() int { return len(vs.docs) }

// Clear forgets every view (lineage switched off).
func (vs *Views) Clear() { vs.docs, vs.views = nil, nil }
