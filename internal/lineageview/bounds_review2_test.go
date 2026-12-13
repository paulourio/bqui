package lineageview

import (
	"math"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

func layoutOf(t *testing.T, sc *Scene, dir dag.Dir, m Metrics) dag.Layout {
	t.Helper()

	lay, err := sc.D.Layout(Input(sc, &View{}, dir, NameFull, m), nil)
	if err != nil {
		t.Fatal(err)
	}

	return lay
}

func finiteRect(r dag.Rect) bool {
	for _, v := range []float64{r.X, r.Y, r.W, r.H} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}

	return true
}

// TestUnusableScale: Metrics{} and a NaN or infinite scale lay out at
// scale 1 instead of collapsing every node to a point or poisoning the
// drawing with NaN; Fit and Restore read NaN sizes as 0.
func TestUnusableScale(t *testing.T) {
	g := lineage.Graph{
		Strings: []string{"a", "1 · SELECT", "<Result>"},
		Nodes: []lineage.Node{
			{Key: 1, Kind: lineage.KindTable, Name: 0, Version: 1, Parent: -1, Frame: -1, Line: 1, Column: 1},
			{Key: 2, Kind: lineage.KindBox, Op: lineage.OpSelect, Name: 1, Stmt: 1, Parent: -1, Frame: -1, Line: 1, Column: 1},
			{Key: 3, Kind: lineage.KindResult, Name: 2, Stmt: 1, Parent: -1, Frame: -1, Line: 1, Column: 1},
		},
		Out: []int32{0, 1, 2, 2},
		Adj: []int32{1, 2},
	}

	sc, err := NewScene(g, time.Now(), 1, "")
	if err != nil {
		t.Fatal(err)
	}

	control := layoutOf(t, sc, dag.TopToBottom, FixedMetrics(1))

	for _, m := range []Metrics{{}, FixedMetrics(math.NaN()), FixedMetrics(math.Inf(1)), FixedMetrics(-2)} {
		lay := layoutOf(t, sc, dag.TopToBottom, m)
		if lay.Width != control.Width || lay.Height != control.Height {
			t.Errorf("scale %v: %v × %v, want the scale-1 %v × %v", m.Scale, lay.Width, lay.Height, control.Width, control.Height)
		}

		for i, r := range lay.Rects {
			if !finiteRect(r) || r.W <= 0 {
				t.Errorf("scale %v: rect %d = %+v", m.Scale, i, r)
			}
		}
	}

	size, off := Fit(100, 100, math.NaN(), math.Inf(1), dag.TopToBottom)
	if size != (dag.Size{W: 100, H: 100}) || off != (dag.Point{}) {
		t.Errorf("Fit(NaN view) = %+v, %+v", size, off)
	}

	if size, off := Fit(100, 50, 300, 200, dag.TopToBottom); size != (dag.Size{W: 300, H: 200}) || off.X != 100 {
		t.Errorf("control: Fit = %+v, %+v", size, off)
	}

	v := &View{Anchor: sc.Key(1), AnchorOff: dag.Point{X: math.NaN()}}
	if at := Restore(sc, &control, v, math.NaN(), math.NaN()); math.IsNaN(at.X) || math.IsNaN(at.Y) {
		t.Errorf("Restore with NaN = %+v", at)
	}
}

// TestDepthCap: past dag.MaxDepth nested frames, the paint order breaks
// ties as dag.Layout.Hit does (by depth, capped alike, then index), so
// the leaf drawn on top is the one a click reaches.
func TestDepthCap(t *testing.T) {
	frames := make([]lineage.Frame, 18)
	for i := range frames {
		frames[i] = lineage.Frame{Key: uint64(100 + i), Label: 0, Text: 1, Kind: lineage.FrameLoop, Parent: int32(i - 1), Line: 1, Column: 1}
	}

	g := lineage.Graph{
		Strings: []string{"WHILE", "TRUE", "nodeA", "nodeB"},
		Frames:  frames,
		Nodes: []lineage.Node{
			{Key: 10, Kind: lineage.KindTable, Name: 2, Version: 1, Parent: -1, Frame: 17, Line: 1, Column: 1},
			{Key: 20, Kind: lineage.KindTable, Name: 3, Version: 1, Parent: -1, Frame: 15, Line: 1, Column: 1},
		},
		Out: []int32{0, 0, 0},
	}

	sc, err := NewScene(g, time.Now(), 1, "")
	if err != nil {
		t.Fatal(err)
	}

	for i, d := range sc.Depth {
		if d > dag.MaxDepth {
			t.Errorf("Depth[%d] = %d, past dag.MaxDepth", i, d)
		}
	}

	// The layout moves both leaves to depth MaxDepth; Hit then prefers the
	// larger index, and so must the paint order (depth, then index).
	a, b := int32(len(frames)), int32(len(frames)+1)
	if sc.Depth[a] != dag.MaxDepth || sc.Depth[b] != dag.MaxDepth {
		t.Errorf("leaf depths %d and %d, want both %d", sc.Depth[a], sc.Depth[b], dag.MaxDepth)
	}

	// Control: a leaf above the cap keeps its own depth.
	if d := sc.Depth[14]; d != 15 {
		t.Errorf("control: frame 14 at depth %d, want 15", d)
	}
}

// TestLaneElbow: a route between sibling lanes runs, between its ends'
// levels, outside both lanes, and a dirty rectangle on that run repaints
// it; LaneElbow and the old Elbow both stay inside the culled box.
func TestLaneElbow(t *testing.T) {
	g := lineage.Graph{
		Strings: []string{"IF", "c", "ELSE", "1 · CREATE TEMP t", "2 · SELECT"},
		Frames: []lineage.Frame{
			{Key: 1, Label: 0, Text: 1, Kind: lineage.FrameIf, Parent: -1, Line: 1, Column: 1},
			{Key: 2, Label: 0, Text: 1, Kind: lineage.FrameLane, Parent: 0, Line: 1, Column: 1},
			{Key: 3, Label: 2, Text: 1, Kind: lineage.FrameLane, Parent: 0, Line: 2, Column: 1},
		},
		Nodes: []lineage.Node{
			{Key: 10, Kind: lineage.KindBox, Op: lineage.OpCreateTemp, Name: 3, Stmt: 1, Parent: -1, Frame: 1, Line: 1, Column: 1},
			{Key: 20, Kind: lineage.KindBox, Op: lineage.OpSelect, Name: 4, Stmt: 2, Parent: -1, Frame: 2, Line: 2, Column: 1},
		},
		Out: []int32{0, 1, 1},
		Adj: []int32{1},
	}

	sc, err := NewScene(g, time.Now(), 1, "")
	if err != nil {
		t.Fatal(err)
	}

	gm := GeomAt(1)

	for _, dir := range []dag.Dir{dag.LeftToRight, dag.TopToBottom} {
		lay := layoutOf(t, sc, dir, FixedMetrics(1))
		if len(lay.Routes) != 1 || EdgeStyle(sc, lay.Routes[0]) != Lane {
			t.Fatalf("dir %d: routes %+v", dir, lay.Routes)
		}

		rt := lay.Routes[0]
		lanes := []dag.Rect{lay.Rects[1], lay.Rects[2]}

		for _, path := range [][]dag.Point{LaneElbow(sc, &lay, rt, gm.Inset/2), Elbow(rt.A, rt.B, dir, 2*gm.Inset)} {
			run := dag.Rect{X: min(path[1].X, path[2].X), Y: min(path[1].Y, path[2].Y), W: math.Abs(path[2].X - path[1].X), H: math.Abs(path[2].Y - path[1].Y)}

			var p Paint

			PaintList(sc, &lay, dag.Rect{X: run.X - 0.5, Y: run.Y - 0.5, W: max(run.W, 1), H: max(run.H, 1)}, &p)

			if len(p.Routes) != 1 {
				t.Errorf("dir %d: a dirty rectangle on the run %+v repaints %d routes, want 1", dir, run, len(p.Routes))
			}
		}

		ln := LaneElbow(sc, &lay, rt, gm.Inset/2)
		for _, r := range lanes {
			inside := r.X < ln[1].X && ln[1].X < r.X+r.W
			if dir == dag.LeftToRight {
				inside = r.Y < ln[1].Y && ln[1].Y < r.Y+r.H
			}

			if inside {
				t.Errorf("dir %d: the elbow's run at %+v crosses lane %+v", dir, ln[1], r)
			}
		}
	}

	// Control: a dirty rectangle away from the route repaints none.
	lay := layoutOf(t, sc, dag.TopToBottom, FixedMetrics(1))

	var p Paint

	PaintList(sc, &lay, dag.Rect{X: lay.Width + 100, Y: lay.Height + 100, W: 10, H: 10}, &p)

	if len(p.Routes) != 0 {
		t.Errorf("control: %d routes far from the drawing", len(p.Routes))
	}
}
