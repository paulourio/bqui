package lineageview

import (
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// ActKind is what a click does.
type ActKind uint8

// Click actions.
const (
	ActNone   ActKind = iota
	ActGoTo           // move the editor to Pos
	ActToggle         // expand or collapse the box with Key
)

// Action is a click's effect.
type Action struct {
	Kind ActKind
	Pos  lineage.Pos
	Key  uint64
	Elem int32 // the element hit, -1 for none
}

// Click maps a click of clicks clicks at p to an action. A double click
// on a box, or a click on its ▸, toggles it; any other click on an
// element goes to its source. While the graph is stale the positions may
// be out of date, so going to the source is off; toggling still works.
func Click(sc *Scene, lay *dag.Layout, p dag.Point, clicks int, stale bool, g Geom, m Metrics) Action {
	i := lay.Hit(p)
	if i < 0 {
		return Action{Elem: -1}
	}

	if sc.IsBox(i) && (clicks >= 2 || contains(DisclosureRect(lay.Rects[i], g, m), p)) {
		return Action{Kind: ActToggle, Key: sc.Key(i), Elem: i}
	}

	pos, ok := sc.Pos(i)
	if !ok || stale {
		return Action{Elem: i}
	}

	return Action{Kind: ActGoTo, Pos: pos, Key: sc.Key(i), Elem: i}
}

// DisclosureRect is the ▸/▾ of a box at r: the start of its title line,
// padded so it is easy to hit.
func DisclosureRect(r dag.Rect, g Geom, m Metrics) dag.Rect {
	return dag.Rect{X: r.X, Y: r.Y, W: g.PadX + g.Disclosure, H: m.Title.Line + 2*g.PadY}
}

func contains(r dag.Rect, p dag.Point) bool {
	return p.X >= r.X && p.X <= r.X+r.W && p.Y >= r.Y && p.Y <= r.Y+r.H
}
