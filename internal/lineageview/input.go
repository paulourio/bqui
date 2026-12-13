package lineageview

import (
	"strconv"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// Geom is the canvas geometry at one interface size; the layout input and
// the drawing share it, so text always fits the boxes laid out for it.
type Geom struct {
	PadX, PadY  float64 // text inset inside a node
	Disclosure  float64 // the ▸/▾ column of a box
	BadgeGap    float64 // before each badge
	Inset       float64 // frame, lane and expanded box content inset
	MinW        float64 // narrowest node
	Radius      float64
	Gap, Layers float64 // dag.Spacing NodeGap and LayerGap
	Margin      float64
}

// GeomAt is the geometry at interface scale s.
func GeomAt(s float64) Geom {
	return Geom{
		PadX: 10 * s, PadY: 6 * s, Disclosure: 14 * s, BadgeGap: 6 * s, Inset: 8 * s, MinW: 48 * s,
		Radius: 6 * s, Gap: 14 * s, Layers: 40 * s, Margin: 20 * s,
	}
}

// BackBadge is where the ↻ of a node that a hidden Back route points at
// goes: a pill straddling its top edge at the right, above the title
// line, so the node needs no room for it (the layout cannot know which
// nodes a Back route will reach).
func BackBadge(r dag.Rect, g Geom, m Metrics) dag.Rect {
	w := m.Badge.Width("↻") + 2*g.PadY
	h := m.Badge.Line

	return dag.Rect{X: r.X + r.W - g.PadX - w, Y: r.Y - h/2, W: w, H: h}
}

// Badges are node n's badge texts, in drawing order.
func Badges(n *lineage.Node) []string {
	var out []string

	if n.Kind == lineage.KindVar {
		out = append(out, "var")
	}

	if n.Flags&lineage.FlagDynamic != 0 {
		out = append(out, "dynamic")
	}

	if n.Flags&lineage.FlagUnknown != 0 {
		out = append(out, "?")
	}

	if n.Flags&lineage.FlagLoop != 0 {
		out = append(out, "↻")
	}

	return out
}

// Detail is the second line of element i: "3 CTEs" under a box with
// CTEs, "reads and writes unknown" under a dynamic box, else "".
func Detail(sc *Scene, i int32, ctes []int32) string {
	n := sc.Node(i)

	switch {
	case n == nil:
		return ""
	case n.Kind == lineage.KindDynamic:
		return "reads and writes unknown"
	case n.Kind == lineage.KindBox && ctes != nil && ctes[i] > 0:
		if ctes[i] == 1 {
			return "1 CTE"
		}

		return strconv.Itoa(int(ctes[i])) + " CTEs"
	}

	return ""
}

// CTECounts counts each box element's CTE members (the "+N more" node
// counts for its N).
func CTECounts(sc *Scene) []int32 {
	out := make([]int32, sc.Len())

	for i, n := range sc.G.Nodes {
		if n.Parent < 0 {
			continue
		}

		box := sc.ElemOf(int(n.Parent))
		if box < 0 {
			continue
		}

		switch n.Kind {
		case lineage.KindCTE:
			out[box]++
		case lineage.KindMore:
			out[box] += n32(moreCount(sc.G.Title(i)))
		default: // finals and fold nodes are no CTEs
		}
	}

	return out
}

// moreCount reads N from "+N more".
func moreCount(s string) int {
	n := 0

	for _, r := range s[min(1, len(s)):] {
		if r < '0' || r > '9' {
			break
		}

		n = n*10 + int(r-'0')
	}

	return n
}

// Input is the layout input of sc for view v in direction dir with
// table names in detail nm, sized with m: each element's size from its
// title, detail line and badges, insets for frames, lanes and expanded
// boxes, and the spacing, all at m.Scale. A scale that is not a finite
// positive number reads as FixedMetrics(1).
func Input(sc *Scene, v *View, dir dag.Dir, nm Names, m Metrics) dag.Input {
	if !usableScale(m.Scale) {
		m = FixedMetrics(1) // Metrics{} or a NaN scale would collapse or poison every size
	}

	g := GeomAt(m.Scale)
	n := sc.Len()
	sizes := make([]dag.Size, n)
	insets := make([]dag.Insets, n)
	ctes := CTECounts(sc)

	for i := range n32(n) {
		sizes[i], insets[i] = elemSize(sc, i, g, m, ctes, nm)
	}

	in := dag.Input{
		Dir:     dir,
		Spacing: dag.Spacing{NodeGap: g.Gap, LayerGap: g.Layers, Margin: g.Margin},
		Sizes:   sizes,
		Insets:  insets,
	}

	if v != nil {
		in.Collapsed = v.Collapsed(sc)
	} else {
		in.Collapsed = (&View{}).Collapsed(sc)
	}

	return in
}

// TitleBar is the height of a frame's, lane's or expanded box's title
// bar.
func TitleBar(g Geom, m Metrics) float64 { return m.Title.Line + 2*g.PadY }

func elemSize(sc *Scene, i int32, g Geom, m Metrics, ctes []int32, nm Names) (dag.Size, dag.Insets) {
	w := m.Title.Width(sc.Title(i, nm)) + 2*g.PadX
	h := m.Title.Line + 2*g.PadY

	if sc.IsFrame(i) {
		bar := TitleBar(g, m)

		return dag.Size{W: max(w, g.MinW), H: bar}, dag.Insets{Top: bar, Left: g.Inset, Bottom: g.Inset, Right: g.Inset}
	}

	node := sc.Node(i)
	for _, b := range Badges(node) {
		w += g.BadgeGap + m.Badge.Width(b) + 2*g.PadY
	}

	if sc.IsBox(i) {
		w += g.Disclosure
	}

	if d := Detail(sc, i, ctes); d != "" {
		w = max(w, m.Detail.Width(d)+2*g.PadX)
		h += m.Detail.Line
	}

	var in dag.Insets
	if sc.IsBox(i) {
		in = dag.Insets{Top: TitleBar(g, m), Left: g.Inset, Bottom: g.Inset, Right: g.Inset}
	}

	return dag.Size{W: max(w, g.MinW), H: h}, in
}

// Direction names, as UIState.LineageLayout saves them.
const (
	DirLeftToRight = "left-to-right"
	DirTopToBottom = "top-to-bottom"
)

// DefaultDir is the direction of a window with none saved.
const DefaultDir = dag.TopToBottom

// DirName is dir's saved name.
func DirName(dir dag.Dir) string {
	if dir == dag.LeftToRight {
		return DirLeftToRight
	}

	return DirTopToBottom
}

// ParseDir reads a saved direction; anything else, "" included, is
// DefaultDir.
func ParseDir(s string) dag.Dir {
	switch s {
	case DirLeftToRight:
		return dag.LeftToRight
	case DirTopToBottom:
		return dag.TopToBottom
	}

	return DefaultDir
}
