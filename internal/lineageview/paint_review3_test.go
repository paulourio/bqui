package lineageview

import (
	"math"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// TestPaintListReusedAcrossLayouts: one Paint kept across a relayout
// (and a new scene) still finds the lane route whose elbow alone meets
// the dirty rectangle, and a repaint allocates nothing.
func TestPaintListReusedAcrossLayouts(t *testing.T) {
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

	var p Paint

	// First a scene without lanes, whose route list is empty.
	plain, err := NewScene(lineage.Graph{
		Strings: []string{"a", "1 · SELECT"},
		Nodes: []lineage.Node{
			{Key: 1, Kind: lineage.KindTable, Name: 0, Version: 1, Parent: -1, Frame: -1, Line: 1, Column: 1},
			{Key: 2, Kind: lineage.KindBox, Op: lineage.OpSelect, Name: 1, Stmt: 1, Parent: -1, Frame: -1, Line: 1, Column: 1},
		},
		Out: []int32{0, 1, 1},
		Adj: []int32{1},
	}, time.Now(), 1, "")
	if err != nil {
		t.Fatal(err)
	}

	plainLay := layoutOf(t, plain, dag.TopToBottom, FixedMetrics(1))
	PaintList(plain, &plainLay, dag.Rect{W: plainLay.Width, H: plainLay.Height}, &p)

	for _, dir := range []dag.Dir{dag.LeftToRight, dag.TopToBottom, dag.LeftToRight} {
		sc, err := NewScene(g, time.Now(), 1, "")
		if err != nil {
			t.Fatal(err)
		}

		for range 2 { // two layouts of one scene; the outer loop makes new scenes
			lay := layoutOf(t, sc, dir, FixedMetrics(1))
			pts := Elbow(lay.Routes[0].A, lay.Routes[0].B, dir, 2*GeomAt(1).Inset)
			run := dag.Rect{X: min(pts[1].X, pts[2].X) - 0.5, Y: min(pts[1].Y, pts[2].Y) - 0.5, W: max(math.Abs(pts[2].X-pts[1].X), 1), H: max(math.Abs(pts[2].Y-pts[1].Y), 1)}

			PaintList(sc, &lay, run, &p)

			if len(p.Routes) != 1 {
				t.Fatalf("dir %d: %d routes on the elbow's run", dir, len(p.Routes))
			}

			if n := testing.AllocsPerRun(20, func() { PaintList(sc, &lay, run, &p) }); n != 0 {
				t.Errorf("dir %d: a repaint allocates %v", dir, n)
			}
		}
	}
}
