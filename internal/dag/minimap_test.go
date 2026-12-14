package dag

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestMinimapFits(t *testing.T) {
	cases := []struct {
		name             string
		docW, docH       float64
		wantW, wantH     float64
		wantScale        float64
		maxW, maxH, padd float64
	}{
		{"wide graph", 2000, 500, 200, 56, 0.096, 200, 140, 4},
		{"tall graph", 400, 4000, 21.2, 140, 0.033, 200, 140, 4},
		{"small graph is not enlarged", 100, 50, 108, 58, 1, 200, 140, 4},
	}

	for _, c := range cases {
		m := NewMinimap(c.docW, c.docH, c.maxW, c.maxH, c.padd)

		if !near(m.Scale, c.wantScale) || !near(m.Width, c.wantW) || !near(m.Height, c.wantH) {
			t.Errorf("%s: scale %v size %vx%v, want %v %vx%v", c.name, m.Scale, m.Width, m.Height, c.wantScale, c.wantW, c.wantH)
		}

		if m.Width > c.maxW+1e-9 || m.Height > c.maxH+1e-9 {
			t.Errorf("%s: %vx%v exceeds the box %vx%v", c.name, m.Width, m.Height, c.maxW, c.maxH)
		}
	}

	for _, z := range []Minimap{NewMinimap(0, 10, 200, 140, 4), NewMinimap(10, 10, 6, 140, 4)} {
		if z != (Minimap{}) {
			t.Errorf("degenerate input gave %+v, want the zero Minimap", z)
		}
	}

	if p := (Minimap{}).ToDoc(Point{X: 5, Y: 5}); p != (Point{}) {
		t.Errorf("zero Minimap ToDoc = %+v", p)
	}
}

func TestMinimapRoundTripAndViewport(t *testing.T) {
	m := NewMinimap(1000, 800, 200, 200, 10) // scale 0.18

	for _, p := range []Point{{0, 0}, {1000, 800}, {123.5, 456.25}} {
		if back := m.ToDoc(m.ToMap(p)); !near(back.X, p.X) || !near(back.Y, p.Y) {
			t.Errorf("round trip %+v → %+v", p, back)
		}
	}

	v := m.Viewport(Rect{X: 100, Y: 200, W: 300, H: 100})
	if !near(v.X, 10+18) || !near(v.Y, 10+36) || !near(v.W, 54) || !near(v.H, 18) {
		t.Errorf("viewport = %+v", v)
	}

	// A visible area past the graph (magnified out, or scrolled to the
	// edge with elastic overscroll) is cut to it.
	v = m.Viewport(Rect{X: -50, Y: 700, W: 2000, H: 400})
	if !near(v.X, 10) || !near(v.W, 180) || !near(v.Y, 10+126) || !near(v.H, 18) {
		t.Errorf("cut viewport = %+v", v)
	}
}

func TestMinimapPanTo(t *testing.T) {
	m := NewMinimap(1000, 800, 200, 200, 10)

	cases := []struct {
		name string
		at   Point // document point clicked
		want Point
	}{
		{"middle", Point{500, 400}, Point{350, 300}},
		{"top-left corner clamps", Point{10, 10}, Point{0, 0}},
		{"bottom-right corner clamps", Point{990, 790}, Point{700, 600}},
	}

	for _, c := range cases {
		got := m.PanTo(m.ToMap(c.at), 300, 200)
		if !near(got.X, c.want.X) || !near(got.Y, c.want.Y) {
			t.Errorf("%s: PanTo = %+v, want %+v", c.name, got, c.want)
		}
	}

	// A visible area larger than the graph stays at the origin.
	if got := m.PanTo(m.ToMap(Point{500, 400}), 2000, 2000); got != (Point{}) {
		t.Errorf("oversized visible area panned to %+v", got)
	}
}

func TestOverflows(t *testing.T) {
	cases := []struct {
		name    string
		visible Rect
		want    bool
	}{
		{"whole graph", Rect{0, 0, 1000, 800}, false},
		{"larger than the graph", Rect{0, 0, 1400, 900}, false},
		{"rounding", Rect{0.2, 0, 999.9, 799.7}, false},
		{"narrower", Rect{0, 0, 600, 800}, true},
		{"scrolled down", Rect{0, 100, 1000, 800}, true},
		{"shorter", Rect{0, 0, 1000, 500}, true},
	}

	for _, c := range cases {
		if got := Overflows(1000, 800, c.visible); got != c.want {
			t.Errorf("%s: Overflows = %v, want %v", c.name, got, c.want)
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

// TestMinimapNonFinite: a NaN or infinite size gives the zero minimap;
// finite sizes still fit (control).
func TestMinimapNonFinite(t *testing.T) {
	for _, args := range [][5]float64{
		{math.NaN(), 200, 100, 100, 4},
		{100, math.Inf(1), 100, 100, 4},
		{100, 200, math.Inf(1), 100, 4},
		{100, 200, 100, 100, math.NaN()},
	} {
		if m := NewMinimap(args[0], args[1], args[2], args[3], args[4]); m != (Minimap{}) {
			t.Errorf("NewMinimap%v = %+v, want zero", args, m)
		}
	}

	if m := NewMinimap(400, 200, 100, 100, 4); m.Scale <= 0 || m.Width > 100 {
		t.Errorf("control: NewMinimap = %+v", m)
	}
}
