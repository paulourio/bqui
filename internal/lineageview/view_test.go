package lineageview

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/dag"
)

// singleStatement is a query with one statement box.
var singleStatement = []string{
	"WITH a AS (SELECT id FROM p.t), b AS (SELECT id FROM a) SELECT id FROM b;",
}

// MaxExpanded: one key past the cap forgets the oldest; at the cap all
// stay.
func TestViewExpandedCap(t *testing.T) {
	for _, n := range []int{MaxExpanded, MaxExpanded + 1} {
		v := &View{Touched: true}
		for k := range n {
			v.Toggle(nil, uint64(k+1))
		}

		if v.ExpandedCount() != MaxExpanded {
			t.Errorf("%d toggles keep %d keys, want %d", n, v.ExpandedCount(), MaxExpanded)
		}

		if first := v.Expanded(1); first != (n == MaxExpanded) {
			t.Errorf("%d toggles: first key expanded %v", n, first)
		}

		if !v.Expanded(uint64(n)) {
			t.Errorf("%d toggles: newest key not expanded", n)
		}
	}
}

// MaxViews: a 65th document evicts the least recently used; 64 keep all.
func TestViewsCap(t *testing.T) {
	var vs Views

	for i := range MaxViews {
		vs.Get(strconv.Itoa(i)).Mag = float64(i)
	}

	if vs.Len() != MaxViews || !vs.Has("0") {
		t.Fatalf("%d docs keep %d views (doc 0 kept: %v)", MaxViews, vs.Len(), vs.Has("0"))
	}

	vs.Get("0") // now the most recent; doc 1 is the oldest
	vs.Get("new")

	if vs.Len() != MaxViews || vs.Has("1") || !vs.Has("0") || vs.Get("0").Mag != 0 {
		t.Errorf("after a 65th doc: %d views, doc 1 kept %v, doc 0 kept %v", vs.Len(), vs.Has("1"), vs.Has("0"))
	}

	if v := vs.Get("other"); v.Mag != 1 {
		t.Errorf("new view at magnification %v", v.Mag)
	}

	vs.Clear()

	if vs.Len() != 0 {
		t.Errorf("Clear kept %d views", vs.Len())
	}
}

// Keys survive an edit that renumbers nodes: a statement inserted above
// the expanded box leaves it expanded.
func TestViewKeysSurviveRenumbering(t *testing.T) {
	before := scene(t, twoStatements...)
	box := find(t, before, "2 · SELECT")

	v := &View{Mag: 1}
	v.Toggle(before, before.Key(box))

	after := scene(t, append([]string{"CREATE TEMP TABLE x AS SELECT 1 AS k FROM prod.other;"}, twoStatements...)...)
	moved := find(t, after, "3 · SELECT")

	if moved == box {
		t.Fatalf("the insert did not renumber the box (element %d)", box)
	}

	if c := v.Collapsed(after); c[moved] {
		t.Error("the expanded box collapsed after the renumbering edit")
	}
}

// The default expansion holds until the first toggle, which keeps it.
func TestViewDefaultExpansion(t *testing.T) {
	if got := DefaultExpanded(scene(t, twoStatements...)); got != nil {
		t.Errorf("two statements expand %v by default", got)
	}

	sc := scene(t, singleStatement...)
	if got := DefaultExpanded(sc); len(got) != 1 {
		t.Errorf("one statement expands %v by default, want its box", got)
	}
	box := find(t, sc, "1 · SELECT")

	v := &View{Mag: 1}
	if v.Collapsed(sc)[box] {
		t.Fatal("a single statement starts collapsed")
	}

	v.Toggle(sc, sc.Key(box))

	if !v.Collapsed(sc)[box] || !v.Touched {
		t.Error("the first toggle did not collapse the default-expanded box")
	}

	v.ExpandAll(sc)

	if v.Collapsed(sc)[box] {
		t.Error("ExpandAll left the box collapsed")
	}

	v.CollapseAll()

	if !v.Collapsed(sc)[box] {
		t.Error("CollapseAll left the box expanded")
	}

	c := v.Clone()
	c.Toggle(sc, sc.Key(box))

	if v.Expanded(sc.Key(box)) {
		t.Error("a clone shares the expanded keys")
	}
}

func TestFontMetricsWidth(t *testing.T) {
	m := FixedMetrics(1).Title

	for _, c := range []struct {
		s    string
		want float64
	}{
		{"", 0},
		{"ab", 2 * m.ASCII[0]},
		{"é", m.Other},
		{"a↻", m.ASCII[0] + m.Other},
	} {
		if got := m.Width(c.s); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("Width(%q) = %v, want %v", c.s, got, c.want)
		}
	}
}

// Sizes grow with the label and scale linearly with the interface size.
func TestInputSizes(t *testing.T) {
	short := scene(t, "SELECT id FROM a.b;")
	long := scene(t, "SELECT id FROM a."+strings.Repeat("b", 60)+";")

	size := func(sc *Scene, scale float64, title string) dag.Size {
		in := Input(sc, nil, dag.LeftToRight, NameFull, FixedMetrics(scale))

		return in.Sizes[find(t, sc, title)]
	}

	s1, s2 := size(short, 1, "a.b"), size(long, 1, "a."+strings.Repeat("b", 60))
	if s2.W <= s1.W || s2.H != s1.H {
		t.Errorf("sizes %v (short) and %v (long)", s1, s2)
	}

	if d := size(long, 2, "a."+strings.Repeat("b", 60)); math.Abs(d.W-2*s2.W) > 1e-9 || math.Abs(d.H-2*s2.H) > 1e-9 {
		t.Errorf("at 2× %v, at 1× %v", d, s2)
	}

	in := Input(scene(t, controlFlow...), nil, dag.TopToBottom, NameFull, FixedMetrics(1))
	if in.Dir != dag.TopToBottom || in.Spacing.LayerGap <= 0 {
		t.Errorf("input %v %v", in.Dir, in.Spacing)
	}
}

// The IF frame is laid out as lanes: one layer, members abutting.
func TestInputLanes(t *testing.T) {
	sc := scene(t, controlFlow...)
	ifFrame := find(t, sc, "IF is_full")

	lay := layout(t, sc, nil, dag.LeftToRight, FixedMetrics(1))

	lanes := 0

	for i := range int32(sc.Len()) {
		if sc.D.Parent(i) == ifFrame {
			lanes++

			if lay.Layer[i] != 0 {
				t.Errorf("lane %q in layer %d", sc.Title(i, NameFull), lay.Layer[i])
			}
		}
	}

	if lanes != 2 {
		t.Errorf("IF has %d lanes, want 2", lanes)
	}
}

// The back-edge ↻ sits on the node's top edge, clear of its title line,
// so no title is clipped for it.
func TestBackBadgeClearOfTitle(t *testing.T) {
	for _, scale := range []float64{1, 1.5} {
		g, m := GeomAt(scale), FixedMetrics(scale)
		r := dag.Rect{X: 100, Y: 50, W: 120, H: m.Title.Line + 2*g.PadY}
		b := BackBadge(r, g, m)

		if b.Y+b.H > r.Y+g.PadY || b.X < r.X || b.X+b.W > r.X+r.W {
			t.Errorf("scale %v: badge %v overlaps the title line of %v", scale, b, r)
		}

		if b.Y > r.Y || b.Y+b.H < r.Y {
			t.Errorf("scale %v: badge %v does not sit on the top edge %v", scale, b, r.Y)
		}
	}
}

func TestDirNames(t *testing.T) {
	for _, d := range []dag.Dir{dag.LeftToRight, dag.TopToBottom} {
		if ParseDir(DirName(d)) != d {
			t.Errorf("%v does not round-trip", d)
		}
	}

	if ParseDir("") != dag.TopToBottom || ParseDir("sideways") != dag.TopToBottom || DefaultDir != dag.TopToBottom {
		t.Error("unknown names are not top to bottom")
	}
}

// An edit that adds layers above the anchor keeps the drawing's top in
// view when the view showed it (the top was cut off before), and keeps
// the anchor's offset when the view was scrolled down.
func TestAnchorKeepsTopEdge(t *testing.T) {
	m := FixedMetrics(1)
	before := scene(t, "CREATE TEMP TABLE m AS SELECT id FROM d.b;", "SELECT id FROM m;")
	after := scene(t, "CREATE TABLE d.b AS SELECT id FROM d.a;", "CREATE TEMP TABLE m AS SELECT id FROM d.b;", "SELECT id FROM m;")

	v := &View{Mag: 1}
	lay := layout(t, before, v, dag.TopToBottom, m)
	lay2 := layout(t, after, v, dag.TopToBottom, m)
	b, b2 := lay.Rects[find(t, before, "d.b")], lay2.Rects[find(t, after, "d.b")]

	if b2.Y <= b.Y {
		t.Fatalf("d.b at %v after the edit, %v before: the case needs it to move down", b2, b)
	}

	const viewW, viewH = 400, 60

	if lay2.Height <= viewH {
		t.Fatalf("drawing %v tall: the case needs it taller than the view", lay2.Height)
	}

	v.Hold(before, &lay, dag.Rect{W: viewW, H: viewH})

	if !v.PinTop || !v.PinLeft {
		t.Fatalf("a view at the origin pins top %v, left %v", v.PinTop, v.PinLeft)
	}

	if at := Restore(after, &lay2, v, viewW, viewH); at.Y != 0 {
		t.Errorf("the top was in view, restored to %v", at)
	}

	// Control: the anchor alone scrolls the new top away.
	v.PinTop = false
	if at := Restore(after, &lay2, v, viewW, viewH); at.Y <= 0 {
		t.Errorf("control: unpinned restore at %v; the case does not reproduce the cut", at)
	}

	// Scrolled down: no pin, the anchor's offset holds.
	v.Hold(before, &lay, dag.Rect{Y: b.Y - 4, W: viewW, H: viewH})

	if v.PinTop {
		t.Fatal("a view scrolled down pins the top")
	}

	if at := Restore(after, &lay2, v, viewW, viewH); at.Y != clampScroll(b2.Y-4, lay2.Height-viewH) {
		t.Errorf("scrolled view restored to %v, d.b now at %v", at, b2)
	}
}

// Capture and Restore keep the anchor at the same screen offset when a
// relayout moves it, and fall back to its box, then to the origin.
func TestAnchorRestore(t *testing.T) {
	sc := scene(t, controlFlow...)
	m := FixedMetrics(1)
	v := &View{Mag: 1}

	lay := layout(t, sc, v, dag.LeftToRight, m)
	target := find(t, sc, "agg #2")
	r := lay.Rects[target]
	visible := dag.Rect{X: r.X - 5, Y: r.Y - 7, W: 60, H: 40}

	v.Anchor, v.AnchorUp, v.AnchorOff = Capture(sc, &lay, visible)
	if v.Anchor != sc.Key(target) || v.AnchorOff != (dag.Point{X: 5, Y: 7}) {
		t.Fatalf("captured %x at %v, want %x at {5 7}", v.Anchor, v.AnchorOff, sc.Key(target))
	}

	// Top to bottom moves everything.
	lay2 := layout(t, sc, v, dag.TopToBottom, m)
	at := Restore(sc, &lay2, v, 60, 40)

	r2 := lay2.Rects[target]
	if at.X != r2.X-5 || at.Y != r2.Y-7 {
		t.Errorf("restored origin %v, anchor now at %v", at, r2)
	}

	// Gone: its group, then the origin.
	v.Anchor = 12345

	if v.AnchorUp != 0 {
		if at := Restore(sc, &lay2, v, 60, 40); at == (dag.Point{}) {
			t.Error("a gone anchor did not fall back to its group")
		}
	}

	v.AnchorUp = 0

	if at := Restore(sc, &lay2, v, 60, 40); at != (dag.Point{}) {
		t.Errorf("no anchor restores to %v", at)
	}

	// Hidden inside a collapsed box: the box stands for it.
	sc2 := scene(t, twoStatements...)
	v2 := &View{Mag: 1}
	v2.Toggle(sc2, sc2.Key(find(t, sc2, "2 · SELECT")))
	open := layout(t, sc2, v2, dag.LeftToRight, m)
	daily := find(t, sc2, "daily")
	v2.Anchor, v2.AnchorUp, v2.AnchorOff = Capture(sc2, &open, open.Rects[daily])

	v2.CollapseAll()

	shut := layout(t, sc2, v2, dag.LeftToRight, m)
	box := shut.Rects[find(t, sc2, "2 · SELECT")]

	if at := Restore(sc2, &shut, v2, 1, 1); at.X != clampScroll(box.X, shut.Width-1) {
		t.Errorf("hidden anchor restores to %v, box at %v", at, box)
	}
}

// With no leaf in view, the innermost group in view is the anchor, so
// the next build does not jump to the origin.
func TestAnchorWithoutLeaves(t *testing.T) {
	sc := scene(t, twoStatements...)
	v := &View{Mag: 1}
	box := find(t, sc, "2 · SELECT")
	v.Toggle(sc, sc.Key(box))

	lay := layout(t, sc, v, dag.LeftToRight, FixedMetrics(1))
	r := lay.Rects[box]
	visible := dag.Rect{X: r.X + 1, Y: r.Y + 1, W: 2, H: 2} // the title bar's corner

	if got := lay.NodesIn(visible, nil); len(got) != 0 {
		t.Fatalf("leaves in view %v: the case needs none", got)
	}

	v.Anchor, v.AnchorUp, v.AnchorOff = Capture(sc, &lay, visible)
	if v.Anchor != sc.Key(box) || v.AnchorOff != (dag.Point{X: -1, Y: -1}) {
		t.Fatalf("anchor %x at %v, want the box %x at {-1 -1}", v.Anchor, v.AnchorOff, sc.Key(box))
	}

	lay2 := layout(t, sc, v, dag.TopToBottom, FixedMetrics(1))
	r2 := lay2.Rects[box]

	if at := Restore(sc, &lay2, v, 2, 2); at != (dag.Point{X: clampScroll(r2.X+1, lay2.Width-2), Y: clampScroll(r2.Y+1, lay2.Height-2)}) {
		t.Errorf("restored to %v, box now at %v", at, r2)
	}
}

func layout(t *testing.T, sc *Scene, v *View, dir dag.Dir, m Metrics) dag.Layout {
	t.Helper()

	lay, err := sc.D.Layout(Input(sc, v, dir, NameFull, m), nil)
	if err != nil {
		t.Fatal(err)
	}

	return lay
}

// Fit: a drawing smaller than the view gets a canvas the view's size,
// centred across its layers only; one larger than the view (the
// control) keeps its size and its origin on that axis.
func TestFitCentresAcrossLayers(t *testing.T) {
	cases := []struct {
		name       string
		w, h       float64
		visW, visH float64
		dir        dag.Dir
		size       dag.Size
		off        dag.Point
	}{
		{"top to bottom, narrow and short", 100, 200, 501, 600, dag.TopToBottom, dag.Size{W: 501, H: 600}, dag.Point{X: 200}},
		{"left to right, narrow and short", 300, 100, 800, 401, dag.LeftToRight, dag.Size{W: 800, H: 401}, dag.Point{Y: 150}},
		{"top to bottom, wider than the view", 900, 200, 500, 600, dag.TopToBottom, dag.Size{W: 900, H: 600}, dag.Point{}},
		{"left to right, taller than the view", 300, 700, 800, 400, dag.LeftToRight, dag.Size{W: 800, H: 700}, dag.Point{}},
		{"exactly the view", 500, 400, 500, 400, dag.TopToBottom, dag.Size{W: 500, H: 400}, dag.Point{}},
	}

	for _, c := range cases {
		size, off := Fit(c.w, c.h, c.visW, c.visH, c.dir)
		if size != c.size || off != c.off {
			t.Errorf("%s: Fit = %+v, %+v; want %+v, %+v", c.name, size, off, c.size, c.off)
		}

		if off.X+c.w > size.W || off.Y+c.h > size.H {
			t.Errorf("%s: drawing at %+v overflows the %+v canvas", c.name, off, size)
		}
	}
}
