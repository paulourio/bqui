package plan

import (
	"math"
	"reflect"
	"testing"
)

// TestLayoutAt checks that a scaled layout is the default one with every
// coordinate and size times the scale, and that bad scales read as 1.
func TestLayoutAt(t *testing.T) {
	t.Parallel()

	p := fixture(t)
	base := p.Layout()

	if !reflect.DeepEqual(p.LayoutAt(1), base) {
		t.Fatal("LayoutAt(1) differs from Layout()")
	}

	if base.NodeW != NodeWidth || base.NodeH != NodeHeight {
		t.Errorf("node size %v×%v, want %v×%v", base.NodeW, base.NodeH, NodeWidth, NodeHeight)
	}

	for _, bad := range []float64{0, -1, math.NaN()} {
		if !reflect.DeepEqual(p.LayoutAt(bad), base) {
			t.Errorf("LayoutAt(%v) differs from Layout()", bad)
		}
	}

	const k = 1.5

	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	l := p.LayoutAt(k)

	if !near(l.Width, base.Width*k) || !near(l.Height, base.Height*k) || !near(l.NodeW, NodeWidth*k) || !near(l.NodeH, NodeHeight*k) {
		t.Errorf("scaled sizes %v×%v nodes %v×%v", l.Width, l.Height, l.NodeW, l.NodeH)
	}

	if !reflect.DeepEqual(l.Layers, base.Layers) || len(l.Nodes) != len(base.Nodes) || len(l.Edges) != len(base.Edges) {
		t.Fatal("scaled layout has another structure")
	}

	for id, n := range l.Nodes {
		b := base.Nodes[id]
		if !near(n.X, b.X*k) || !near(n.Y, b.Y*k) || n.Layer != b.Layer || n.Order != b.Order {
			t.Errorf("node %d at %v,%v, want %v,%v", id, n.X, n.Y, b.X*k, b.Y*k)
		}

		for _, m := range l.Nodes {
			if n.ID < m.ID && n.X < m.X+l.NodeW && m.X < n.X+l.NodeW && n.Y < m.Y+l.NodeH && m.Y < n.Y+l.NodeH {
				t.Errorf("nodes %d and %d overlap", n.ID, m.ID)
			}
		}
	}

	for i, e := range l.Edges {
		b := base.Edges[i]
		if e.From != b.From || e.To != b.To || !near(e.A.X, b.A.X*k) || !near(e.A.Y, b.A.Y*k) || !near(e.B.X, b.B.X*k) || !near(e.B.Y, b.B.Y*k) {
			t.Errorf("edge %d: %+v, want %+v scaled", i, e, b)
		}
	}
}

// TestScaledOrigin checks that the origin scales and stays inside the
// new graph, the far edge included.
func TestScaledOrigin(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                          string
		origin                        Point
		ratio, docW, docH, visW, visH float64
		want                          Point
	}{
		{"grow", Point{100, 50}, 2, 1000, 800, 300, 200, Point{200, 100}},
		{"shrink in the middle", Point{200, 100}, 0.5, 600, 500, 300, 200, Point{100, 50}},
		// At 18 pt scrolled to the far edge of a 900 × 700 graph, back
		// to 13: 600·13/18 ≈ 433 would pass the new 650 − 300 = 350.
		{"shrink at the far edge", Point{600, 500}, 13.0 / 18, 650, 505, 300, 200, Point{350, 305}},
		{"graph smaller than the view", Point{40, 30}, 0.5, 200, 150, 300, 200, Point{0, 0}},
		{"negative", Point{-5, -5}, 1.5, 1000, 1000, 300, 200, Point{0, 0}},
	}

	for _, c := range cases {
		got := ScaledOrigin(c.origin, c.ratio, c.docW, c.docH, c.visW, c.visH)
		if math.Abs(got.X-c.want.X) > 1e-9 || math.Abs(got.Y-c.want.Y) > 1e-9 {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
