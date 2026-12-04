package lineageview

import (
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

type paintSceneEntry struct {
	sc  *Scene
	lay dag.Layout
}

var (
	paintScenesOnce   sync.Once
	cachedPaintScenes map[string]paintSceneEntry
)

// paintScenes are laid-out scenes with every box expanded: the golden
// pictures and a nested scene near the caps. Built once per test binary
// because callers treat sc and lay as read-only.
func paintScenes(t testing.TB) map[string]paintSceneEntry {
	t.Helper()

	paintScenesOnce.Do(func() {
		out := map[string]paintSceneEntry{}

		add := func(name string, sc *Scene) {
			v := &View{Mag: 1}
			v.ExpandAll(sc)

			lay, err := sc.D.Layout(Input(sc, v, dag.LeftToRight, NameFull, FixedMetrics(1)), nil)
			if err != nil {
				t.Fatal(err)
			}

			out[name] = paintSceneEntry{sc, lay}
		}

		add("two", scene(t, twoStatements...))
		add("control", scene(t, controlFlow...))
		add("large", scene(t, genScript(40)...))

		sc, err := NewScene(nestedCap(), time.Time{}, 0, "")
		if err != nil {
			t.Fatal(err)
		}

		add("cap", sc)

		cachedPaintScenes = out
	})

	return cachedPaintScenes
}

// nestedCap is a synthetic graph at the caps: 100 loop frames, each with
// 3 boxes of 5 CTEs, and chains of edges.
func nestedCap() lineage.Graph {
	g := lineage.Graph{Strings: []string{"x"}}

	for f := range 100 {
		g.Frames = append(g.Frames, lineage.Frame{Key: uint64(1<<40 + f), Kind: lineage.FrameLoop, Parent: -1, Line: 1, Column: 1})
	}

	var adj [][]int32

	for f := range 100 {
		for b := range 3 {
			box := int32(len(g.Nodes))
			g.Nodes = append(g.Nodes, lineage.Node{Key: uint64(box + 1), Kind: lineage.KindBox, Parent: -1, Frame: int32(f), Line: 1, Column: 1, Stmt: box})
			adj = append(adj, nil)

			for c := range 5 {
				i := int32(len(g.Nodes))
				g.Nodes = append(g.Nodes, lineage.Node{Key: uint64(i + 1), Kind: lineage.KindCTE, Parent: box, Frame: int32(f), Line: 1, Column: 1})
				adj = append(adj, nil)

				if c > 0 {
					adj[i-1] = append(adj[i-1], i)
				}
			}

			if b > 0 {
				adj[box-6] = append(adj[box-6], box)
			}
		}
	}

	g.Out = make([]int32, len(g.Nodes)+1)
	for i, a := range adj {
		g.Out[i+1] = g.Out[i] + int32(len(a))
		g.Adj = append(g.Adj, a...)
	}

	return g
}

func contain(r dag.Rect, p dag.Point) bool {
	return p.X >= r.X && p.X <= r.X+r.W && p.Y >= r.Y && p.Y <= r.Y+r.H
}

// The element drawn last under a point is the one dag.Hit returns.
func TestPaintOrderMatchesHit(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))

	for name, s := range paintScenes(t) {
		var p Paint

		all := dag.Rect{W: s.lay.Width, H: s.lay.Height}
		PaintList(s.sc, &s.lay, all, &p)

		order := append(slices.Clone(p.Groups), p.Leaves...)

		for range 10_000 {
			pt := dag.Point{X: rng.Float64() * s.lay.Width, Y: rng.Float64() * s.lay.Height}
			top := int32(-1)

			for _, i := range order {
				if contain(s.lay.Rects[i], pt) {
					top = i
				}
			}

			if hit := s.lay.Hit(pt); hit != top {
				t.Fatalf("%s at %v: painted on top %d, Hit %d", name, pt, top, hit)
			}
		}
	}
}

// Culling: every element that meets the dirty rect, and none other.
func TestPaintListCulls(t *testing.T) {
	s := paintScenes(t)["large"]
	dirty := dag.Rect{X: s.lay.Width / 3, Y: s.lay.Height / 4, W: 300, H: 200}

	var p Paint
	PaintList(s.sc, &s.lay, dirty, &p)

	listed := map[int32]bool{}
	for _, i := range append(slices.Clone(p.Groups), p.Leaves...) {
		listed[i] = true
	}

	for i := range int32(s.sc.Len()) {
		r := s.lay.Rects[i]
		meets := s.lay.Visible(i) && r.X <= dirty.X+dirty.W && dirty.X <= r.X+r.W && r.Y <= dirty.Y+dirty.H && dirty.Y <= r.Y+r.H

		if meets != listed[i] {
			t.Errorf("element %d meets %v, listed %v", i, meets, listed[i])
		}
	}

	if len(p.Routes) == 0 || len(p.Routes) == len(s.lay.Routes) {
		t.Errorf("%d of %d routes listed", len(p.Routes), len(s.lay.Routes))
	}
}

// Back routes are not drawn; their targets get ↻ unless they have it.
func TestBackRoutes(t *testing.T) {
	sc, lay := scene(t, controlFlow...), dag.Layout{}
	lay.Routes = []dag.Route{{From: 0, To: int32(sc.Len() - 1), Back: true}, {From: 0, To: 1}}

	back := BackTargets(sc, &lay, nil)
	if !back[sc.Len()-1] || back[1] {
		t.Errorf("back targets %v", back)
	}
}

func TestEdgeStyles(t *testing.T) {
	for name, s := range paintScenes(t) {
		for _, r := range s.lay.Routes {
			if st := EdgeStyle(s.sc, r); st == Lane {
				t.Errorf("%s: a lane-to-lane route %s → %s", name, s.sc.Title(r.From, NameFull), s.sc.Title(r.To, NameFull))
			}
		}
	}

	s := paintScenes(t)["control"]
	styles := map[Style]bool{}

	for _, r := range s.lay.Routes {
		styles[EdgeStyle(s.sc, r)] = true
	}

	if !styles[Plain] || !styles[Version] {
		t.Errorf("control-flow styles %v, want plain and version", styles)
	}

	// An edge into a dynamic box (a CALL reading a temp table, say).
	dyn := find(t, s.sc, "8 · EXECUTE IMMEDIATE")
	if st := EdgeStyle(s.sc, dag.Route{From: find(t, s.sc, "agg"), To: dyn}); st != Dynamic {
		t.Errorf("edge into a dynamic box: style %v", st)
	}
}

func TestCurveAndArrow(t *testing.T) {
	a, b := dag.Point{X: 0, Y: 0}, dag.Point{X: 100, Y: 40}

	for _, dir := range []dag.Dir{dag.LeftToRight, dag.TopToBottom} {
		pts := Curve(a, b, dir, nil)
		if len(pts) != curveSteps+1 || pts[0] != a || pts[curveSteps] != b {
			t.Errorf("%v: curve ends %v, %v of %d points", dir, pts[0], pts[len(pts)-1], len(pts))
		}

		if ar := Arrow(b, dir, 6); ar[1] != b || ar[0] == ar[2] {
			t.Errorf("%v: arrow %v", dir, ar)
		}
	}

	// Left to right, the curve leaves a horizontally.
	if pts := Curve(a, b, dag.LeftToRight, nil); pts[1].Y > 1 {
		t.Errorf("curve leaves at %v", pts[1])
	}

	if e := Elbow(a, b, dag.LeftToRight, 10); len(e) != 4 || e[1].Y != 50 {
		t.Errorf("elbow %v", e)
	}
}

func TestShowText(t *testing.T) {
	if !ShowText(1, 1) || ShowText(0.2, 1) || !ShowText(0.5, 1) || ShowText(0.2, 2) {
		t.Error("ShowText thresholds")
	}
}

func center(r dag.Rect) dag.Point { return dag.Point{X: r.X + r.W/2, Y: r.Y + r.H/2} }

func TestClick(t *testing.T) {
	s := paintScenes(t)["control"]
	sc, lay := s.sc, &s.lay
	g, m := GeomAt(1), FixedMetrics(1)

	daily := find(t, sc, "daily")
	if a := Click(sc, lay, center(lay.Rects[daily]), 1, false, g, m); a.Kind != ActGoTo || a.Pos != (lineage.Pos{Line: 9, Column: 6}) {
		t.Errorf("click on daily: %+v", a)
	}

	// A lane's title bar goes to its keyword; the IF frame's to IF.
	for title, want := range map[string]lineage.Pos{"ELSE": {Line: 3, Column: 1}, "IF is_full": {Line: 1, Column: 1}} {
		r := lay.Rects[find(t, sc, title)]
		if a := Click(sc, lay, dag.Point{X: r.X + r.W - 2, Y: r.Y + 2}, 1, false, g, m); a.Kind != ActGoTo || a.Pos != want {
			t.Errorf("click on %s: %+v, want %v", title, a, want)
		}
	}

	box := find(t, sc, "6 · SELECT")
	r := lay.Rects[box]

	if a := Click(sc, lay, dag.Point{X: r.X + 3, Y: r.Y + 3}, 1, false, g, m); a.Kind != ActToggle || a.Key != sc.Key(box) {
		t.Errorf("click on ▸: %+v", a)
	}

	if a := Click(sc, lay, dag.Point{X: r.X + r.W - 3, Y: r.Y + 3}, 2, false, g, m); a.Kind != ActToggle {
		t.Errorf("double click on a box: %+v", a)
	}

	if a := Click(sc, lay, dag.Point{X: r.X + r.W - 3, Y: r.Y + 3}, 1, false, g, m); a.Kind != ActGoTo {
		t.Errorf("click on a box title: %+v", a)
	}

	if a := Click(sc, lay, center(lay.Rects[daily]), 1, true, g, m); a.Kind != ActNone {
		t.Errorf("click while stale: %+v", a)
	}

	if a := Click(sc, lay, dag.Point{X: r.X + 3, Y: r.Y + 3}, 1, true, g, m); a.Kind != ActToggle {
		t.Errorf("toggle while stale: %+v", a)
	}

	if a := Click(sc, lay, dag.Point{X: -10, Y: -10}, 1, false, g, m); a.Kind != ActNone || a.Elem != -1 {
		t.Errorf("click on empty canvas: %+v", a)
	}
}

func TestGrouped(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1234: "-1,234", -100: "-100"} {
		if got := Grouped(n); got != want {
			t.Errorf("Grouped(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestBanners(t *testing.T) {
	when := time.Date(2026, 12, 4, 14, 2, 31, 0, time.Local)

	for cut, want := range map[lineage.Cut]string{
		lineage.CutDocBytes: "Lineage stops at statement 976: the 1 MiB document limit",
		lineage.CutWalk:     "Lineage stops at statement 976: the 100,000-node walk limit",
		lineage.CutDepth:    "Lineage stops at statement 976: the 1,000-level nesting limit",
		lineage.CutNodes:    "Lineage stops at statement 976: the 2,000-node limit",
		lineage.CutEdges:    "Lineage stops at statement 976: the 4,000-edge limit",
		lineage.CutFrames:   "Lineage stops at statement 976: the 500-frame limit",
	} {
		sc, _ := NewScene(lineage.Graph{Out: []int32{0}, Notes: lineage.Notes{Cut: cut, CutStmt: 976, CutAt: lineage.Pos{Line: 5}}}, when, 0, "")
		if b := Banners(Shown{Scene: sc}); len(b) != 1 || b[0].Text != want || b[0].Pos.Line != 5 {
			t.Errorf("cut %v: %+v", cut, b)
		}
	}

	g := flat(dag.MaxNodes, 1)
	g.Notes = lineage.Notes{Dynamic: 2, FirstDynamic: lineage.Pos{Line: 7, Column: 3}, Unparsed: 3, Cut: lineage.CutNodes, CutStmt: 9}
	sc, _ := NewScene(g, when, 0, "")

	b := Banners(Shown{Scene: sc, Stale: true, Since: when, Line: 14})
	kinds := make([]BannerKind, len(b))

	for i := range b {
		kinds[i] = b[i].Kind
	}

	if !slices.Equal(kinds, []BannerKind{BannerStale, BannerCut, BannerDropped, BannerDynamic}) {
		t.Fatalf("banner kinds %v", kinds)
	}

	if b[0].Text != "SQL does not parse (line 14): showing the version from 14:02:31" ||
		!strings.HasPrefix(b[2].Text, "Showing 2,000 of 2,001 nodes: 1 node over the 2,000-node limit") ||
		b[3].Text != "Partial lineage: 2 dynamic statements" || *b[3].Pos != (lineage.Pos{Line: 7, Column: 3}) {
		t.Errorf("banners %+v", b)
	}

	folded, _ := NewScene(boxes(400, 4, 1), when, 0, "")
	if b := Banners(Shown{Scene: folded}); len(b) != 1 || b[0].Text != "1 box stays collapsed: the 2,000-node layout limit" {
		t.Errorf("folded banners %+v", b)
	}

	if b := Banners(Shown{Scene: unparsed(1)}); len(b) != 1 || b[0].Text != "1 statement does not parse" || b[0].Pos.Line != 14 {
		t.Errorf("unparsed banners %+v", b)
	}

	if Note(Shown{Scene: unparsed(1)}) != "The SQL does not parse yet." || Note(Shown{Scene: sc}) != "" {
		t.Error("notes")
	}
}

func BenchmarkPaintList(b *testing.B) {
	s := paintScenes(b)["cap"]

	var p Paint

	b.Run("viewport", func(b *testing.B) {
		vp := dag.Rect{X: s.lay.Width / 2, Y: s.lay.Height / 2, W: 1200, H: 800}
		for b.Loop() {
			PaintList(s.sc, &s.lay, vp, &p)
		}
	})
	b.Run("all", func(b *testing.B) {
		all := dag.Rect{W: s.lay.Width, H: s.lay.Height}
		for b.Loop() {
			PaintList(s.sc, &s.lay, all, &p)
		}
	})
}

func BenchmarkClick(b *testing.B) {
	s := paintScenes(b)["cap"]
	g, m := GeomAt(1), FixedMetrics(1)
	rng := rand.New(rand.NewPCG(3, 4))
	pts := make([]dag.Point, 1024)

	for i := range pts {
		pts[i] = dag.Point{X: rng.Float64() * s.lay.Width, Y: rng.Float64() * s.lay.Height}
	}

	i := 0
	for b.Loop() {
		Click(s.sc, &s.lay, pts[i%len(pts)], 1, false, g, m)
		i++
	}
}
