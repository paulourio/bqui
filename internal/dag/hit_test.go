package dag

import (
	"fmt"
	"testing"
)

// nested is a frame with two lanes; the first lane holds a loop frame
// holding a statement box with two CTEs, the second lane holds a box
// with one CTE; a table sits at the top level and feeds the first CTE.
//
//	0 frame (Lanes)
//	  1 lane
//	    2 loop
//	      3 box
//	        4 cte, 5 cte
//	  6 lane
//	    7 box
//	      8 cte
//	9 table
func nested(dir Dir) (*Graph, Input) {
	nodes := []Node{
		{Parent: -1, Flags: Lanes},
		{Parent: 0},
		{Parent: 1},
		{Parent: 2},
		{Parent: 3},
		{Parent: 3},
		{Parent: 0},
		{Parent: 6},
		{Parent: 7},
		{Parent: -1},
	}
	edges := []Edge{{9, 4}, {4, 5}, {9, 8}}

	g, err := NewGraph(nodes, edges)
	if err != nil {
		panic(err)
	}

	in := uniform(len(nodes), dir)
	in.Insets = make([]Insets, len(nodes))

	for i := range in.Insets {
		in.Insets[i] = Insets{Top: 24, Left: 8, Bottom: 8, Right: 8}
	}

	return g, in
}

func centre(r Rect) Point { return Point{r.X + r.W/2, r.Y + r.H/2} }

func TestHitNested(t *testing.T) {
	t.Parallel()

	for _, d := range []Dir{TopToBottom, LeftToRight} {
		g, in := nested(d)
		l := mustLayout(t, g, in)
		name := fmt.Sprintf("dir %d", d)

		title := func(i int32) Point { r := l.Rects[i]; return Point{r.X + r.W/2, r.Y + 4} }
		pad := func(i int32) Point { r := l.Rects[i]; return Point{r.X + 3, r.Y + r.H/2} }

		cases := []struct {
			what string
			at   Point
			want int32
		}{
			{"a CTE four groups deep", centre(l.Rects[4]), 4},
			{"the box's title bar", title(3), 3},
			{"the box's left padding", pad(3), 3},
			{"the loop's title bar", title(2), 2},
			{"the frame's title bar", title(0), 0},
			{"a top-level table", centre(l.Rects[9]), 9},
			{"empty canvas in the margin", Point{1, 1}, -1},
			{"past the drawing", Point{l.Width + 10, l.Height + 10}, -1},
		}

		for _, c := range cases {
			if got := l.Hit(c.at); got != c.want {
				t.Errorf("%s, %s at %v: Hit = %d, want %d", name, c.what, c.at, got, c.want)
			}
		}

		// Lanes 1 and 6 abut: on their shared border the later one wins.
		r1, r6 := l.Rects[1], l.Rects[6]
		border := Point{r6.X, r6.Y + 2}

		if d == LeftToRight {
			border = Point{r6.X + 2, r6.Y}
		}

		if _, _, _, end := axes(d, r1); end != border.X && end != border.Y {
			t.Fatalf("%s: lanes do not abut: lane 1 ends at %v, lane 6 is %+v", name, end, r6)
		}

		if got := l.Hit(border); got != 6 {
			t.Errorf("%s: shared lane border at %v: Hit = %d, want 6", name, border, got)
		}

		// Collapsed, the box answers for the points of its members.
		in.Collapsed = make([]bool, len(in.Sizes))
		in.Collapsed[3] = true
		lc := mustLayout(t, g, in)

		if got := lc.Hit(centre(lc.Rects[3])); got != 3 {
			t.Errorf("%s: collapsed box: Hit = %d, want 3", name, got)
		}
	}
}

// TestHitTouching checks the tie rule where rectangles share an edge: a
// member flush against its group's border is deeper and wins; between two
// leaves of one level, the larger index wins.
func TestHitTouching(t *testing.T) {
	t.Parallel()

	nodes := []Node{{Parent: -1, Flags: Lanes}, {Parent: 0}, {Parent: 0}}

	for _, d := range []Dir{TopToBottom, LeftToRight} {
		in := uniform(3, d)
		l := mustLayout(t, mustGraph(t, nodes, nil), in)
		a, b, grp := l.Rects[1], l.Rects[2], l.Rects[0]

		corner := Point{grp.X, grp.Y} // on the group's and leaf 1's border
		shared := Point{b.X, b.Y + b.H/2}

		if d == LeftToRight {
			shared = Point{b.X + b.W/2, b.Y}
		}

		if got := l.Hit(corner); got != 1 {
			t.Errorf("dir %d: corner shared by group and leaf: Hit = %d, want 1 (%+v)", d, got, a)
		}

		if got := l.Hit(shared); got != 2 {
			t.Errorf("dir %d: border shared by leaves 1 and 2 at %v: Hit = %d, want 2", d, shared, got)
		}
	}
}
