package lineageview

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

func checkOrder(t *testing.T, sc *Scene) {
	t.Helper()

	for i := range int32(sc.Len()) {
		if p := sc.D.Parent(i); p >= i {
			t.Errorf("element %d (%s) has parent %d", i, sc.Title(i, NameFull), p)
		}

		if f, n := sc.Elem(i); (f < 0) == (n < 0) {
			t.Errorf("element %d splits into frame %d, node %d", i, f, n)
		}
	}
}

func TestSceneTwoStatements(t *testing.T) {
	sc := scene(t, twoStatements...)
	checkOrder(t, sc)

	if sc.Frames != 0 || sc.Odd != 0 || sc.Folded != 0 || sc.D.Dropped().Any() {
		t.Fatalf("frames %d, odd %d, folded %d, dropped %v", sc.Frames, sc.Odd, sc.Folded, sc.D.Dropped())
	}

	var box int32 = -1

	for i := range int32(sc.Len()) {
		if sc.IsBox(i) {
			if box >= 0 {
				t.Fatalf("two expandable boxes: %q and %q", sc.Title(box, NameFull), sc.Title(i, NameFull))
			}

			box = i
		}
	}

	if box < 0 {
		t.Fatal("no expandable box")
	}

	for _, name := range []string{"daily", "spend", "joined"} {
		if c := find(t, sc, name); sc.D.Parent(c) != box {
			t.Errorf("CTE %s has parent %d, want the box %d", name, sc.D.Parent(c), box)
		}
	}
}

func TestSceneControlFlow(t *testing.T) {
	sc := scene(t, controlFlow...)
	checkOrder(t, sc)

	if sc.Odd != 0 {
		t.Errorf("Odd = %d on the IF/ELSE fixture", sc.Odd)
	}

	ifFrame := find(t, sc, "IF is_full")
	elseLane := find(t, sc, "ELSE")

	if !sc.IsFrame(ifFrame) || sc.IsLane(ifFrame) || !sc.IsLane(elseLane) || sc.D.Parent(elseLane) != ifFrame {
		t.Fatalf("IF %d (lane %v), ELSE %d (lane %v, parent %d)", ifFrame, sc.IsLane(ifFrame), elseLane, sc.IsLane(elseLane), sc.D.Parent(elseLane))
	}

	// Positions: the ELSE lane at its keyword (line 3 of the fixture),
	// the IF frame at IF, the WHILE frame at WHILE (line 6).
	for _, c := range []struct {
		title string
		pos   lineage.Pos
	}{
		{"IF is_full", lineage.Pos{Line: 1, Column: 1}},
		{"ELSE", lineage.Pos{Line: 3, Column: 1}},
		{"WHILE i < 3", lineage.Pos{Line: 6, Column: 1}},
		{"daily", lineage.Pos{Line: 9, Column: 6}},
	} {
		if p, ok := sc.Pos(find(t, sc, c.title)); !ok || p != c.pos {
			t.Errorf("Pos(%s) = %v %v, want %v", c.title, p, ok, c.pos)
		}
	}

	if tip := sc.Tooltip(find(t, sc, "5 · INSERT INTO agg")); tip != "5 · INSERT INTO agg\nReads agg from the previous iteration" {
		t.Errorf("↻ tooltip %q", tip)
	}

	for i := range int32(sc.Len()) {
		if j := sc.Index(sc.Key(i)); j > i {
			t.Errorf("Index(Key(%d)) = %d, want the first element with the key", i, j)
		}
	}
}

// Frames count toward dag.MaxNodes: 2,000 nodes plus 1 frame lose one
// node in the layout, and the banner names it; 1,999 plus 1 lose none.
func TestSceneLayoutCap(t *testing.T) {
	for _, c := range []struct {
		nodes, frames, dropped int
	}{
		{dag.MaxNodes - 1, 1, 0},
		{dag.MaxNodes, 1, 1},
		{lineage.MaxNodes, 0, 0},
	} {
		sc, err := NewScene(flat(c.nodes, c.frames), time.Time{}, 0, "")
		if err != nil {
			t.Fatal(err)
		}

		if got := sc.D.Dropped().Nodes; got != c.dropped {
			t.Errorf("%d nodes + %d frames: dropped %d, want %d", c.nodes, c.frames, got, c.dropped)
		}

		if sc.Len() != c.nodes+c.frames-c.dropped {
			t.Errorf("%d nodes + %d frames: %d elements", c.nodes, c.frames, sc.Len())
		}

		if c.dropped > 0 && sc.ElemOf(c.nodes-1) != -1 {
			t.Errorf("the cut node maps to element %d", sc.ElemOf(c.nodes-1))
		}
	}
}

// Past the cap, the last boxes stay collapsed (their members are left
// out) before anything is cut: 400 boxes × 4 CTEs + 1 frame is 2,001
// elements, so one box folds; 2,000 elements fold nothing.
func TestSceneFoldsBoxesAtTheCap(t *testing.T) {
	for _, c := range []struct {
		frames, folded int
	}{
		{0, 0},
		{1, 1},
		{5, 2},
	} {
		sc, err := NewScene(boxes(400, 4, c.frames), time.Time{}, 0, "")
		if err != nil {
			t.Fatal(err)
		}

		if sc.Folded != c.folded || sc.D.Dropped().Any() {
			t.Errorf("%d frames: folded %d (want %d), dropped %v", c.frames, sc.Folded, c.folded, sc.D.Dropped())
		}

		last := int32(sc.Len() - 1)
		if c.folded > 0 && (sc.IsBox(last) || sc.Node(last).Kind != lineage.KindBox) {
			t.Errorf("%d frames: the last box can still expand", c.frames)
		}
	}
}

// lineage cuts edges where the layout would: no edge drop at layout.
func TestEdgeCapsMatch(t *testing.T) {
	if lineage.MaxEdges != dag.MaxEdges || lineage.MaxNodes != dag.MaxNodes {
		t.Fatalf("lineage caps %d/%d, dag caps %d/%d", lineage.MaxNodes, lineage.MaxEdges, dag.MaxNodes, dag.MaxEdges)
	}
}

func BenchmarkScene(b *testing.B) {
	g := build(b, genScript(40)...)
	atCap := boxes(400, 4, 1)

	b.Run("L", func(b *testing.B) {
		for b.Loop() {
			if _, err := NewScene(g, time.Time{}, 0, ""); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Cap", func(b *testing.B) {
		for b.Loop() {
			if _, err := NewScene(atCap, time.Time{}, 0, ""); err != nil {
				b.Fatal(err)
			}
		}
	})
}
