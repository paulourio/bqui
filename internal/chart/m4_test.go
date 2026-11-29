package chart

import (
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
)

func mustDown(t *testing.T, xs, ys []float64, d Domain, columns int) Line {
	t.Helper()

	l, err := Downsample(xs, ys, d, columns)
	if err != nil {
		t.Fatalf("Downsample: %v", err)
	}

	return l
}

func flat(l Line) []Point {
	var out []Point
	for _, s := range l.Segments {
		out = append(out, s...)
	}

	return out
}

func TestDownsampleShapes(t *testing.T) {
	t.Parallel()

	// A spike inside one column survives as that column's maximum.
	xs := make([]float64, 1000)
	ys := make([]float64, 1000)

	for i := range xs {
		xs[i] = float64(i)
	}

	ys[537] = 99

	l := mustDown(t, xs, ys, Domain{0, 999}, 10)
	if !slices.Contains(flat(l), Point{537, 99}) {
		t.Errorf("spike lost: %v", flat(l))
	}

	// A ramp keeps its ends.
	for i := range ys {
		ys[i] = float64(i)
	}

	pts := flat(mustDown(t, xs, ys, Domain{0, 999}, 10))
	if pts[0] != (Point{0, 0}) || pts[len(pts)-1] != (Point{999, 999}) || len(pts) > 40 {
		t.Errorf("ramp: %d points, ends %v %v", len(pts), pts[0], pts[len(pts)-1])
	}

	// Points outside the domain share one column per side.
	out := flat(mustDown(t, []float64{-5, -4, -3, 0, 1, 2, 10, 11, 12}, []float64{1, 2, 3, 4, 5, 6, 7, 8, 9}, Domain{0, 2}, 2))
	if out[0] != (Point{-5, 1}) || out[len(out)-1] != (Point{12, 9}) || slices.Contains(out, Point{-4, 2}) {
		t.Errorf("virtual columns: %v", out)
	}

	// The left virtual column is its own: with a non-monotonic y, the
	// last point left of the view survives as that column's last pick.
	left := flat(mustDown(t, []float64{-5, -4, -3, 0, 1, 2}, []float64{1, 9, 2, 4, 5, 6}, Domain{0, 2}, 2))
	if !slices.Contains(left, Point{-3, 2}) || left[0] != (Point{-5, 1}) {
		t.Errorf("left virtual column: %v", left)
	}

	// Zero-span x: everything in one column.
	z := flat(mustDown(t, []float64{3, 3, 3, 3, 3}, []float64{1, 5, 2, 0, 4}, Domain{3, 3}, 100))
	if !reflect.DeepEqual(z, []Point{{3, 1}, {3, 5}, {3, 0}, {3, 4}}) {
		t.Errorf("zero span: %v", z)
	}
}

// bruteM4 is the reference: per column, the first, last, min and max
// point of a sorted series without gaps.
func bruteM4(xs, ys []float64, d Domain, n int) []Point {
	byCol := map[int][]int{}
	for i, x := range xs {
		c := int(math.Floor((x - d.Min) / (d.Max - d.Min) * float64(n)))
		c = min(c, n-1)
		byCol[c] = append(byCol[c], i)
	}

	var cols []int
	for c := range byCol {
		cols = append(cols, c)
	}

	slices.Sort(cols)

	var out []Point

	for _, c := range cols {
		is := byCol[c]
		lo, hi := is[0], is[0]

		for _, i := range is {
			if ys[i] < ys[lo] {
				lo = i
			}

			if ys[i] > ys[hi] {
				hi = i
			}
		}

		picks := slices.Compact(slices.Sorted(slices.Values([]int{is[0], lo, hi, is[len(is)-1]})))
		for _, i := range picks {
			out = append(out, Point{xs[i], ys[i]})
		}
	}

	return out
}

func randomSeries(r *rand.Rand, n int) ([]float64, []float64) {
	xs, ys := make([]float64, n), make([]float64, n)
	x := 0.0

	for i := range n {
		x += r.Float64()
		xs[i], ys[i] = x, r.NormFloat64()
	}

	return xs, ys
}

func TestDownsampleOracle(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(7, 8))

	for range 50 {
		xs, ys := randomSeries(r, 1+r.IntN(5000))
		d := Domain{xs[0], xs[len(xs)-1]}
		cols := 1 + r.IntN(300)

		l := mustDown(t, xs, ys, d, cols)
		if len(l.Segments) > 1 {
			t.Fatalf("no gaps, %d segments", len(l.Segments))
		}

		if got, want := flat(l), bruteM4(xs, ys, d, cols); !slices.Equal(got, want) {
			t.Fatalf("%d points, %d columns: got %d points, want %d", len(xs), cols, len(got), len(want))
		}

		// The same points shuffled give the same line.
		perm := r.Perm(len(xs))
		sx, sy := make([]float64, len(xs)), make([]float64, len(xs))

		for i, p := range perm {
			sx[i], sy[i] = xs[p], ys[p]
		}

		if got := mustDown(t, sx, sy, d, cols); !reflect.DeepEqual(got, l) {
			t.Fatal("unordered input gives a different line")
		}
	}
}

// TestDownsampleStableOrder: equal x keep row order when the input is
// sorted, so each column's first and last picks are its first and last
// rows.
func TestDownsampleStableOrder(t *testing.T) {
	t.Parallel()

	xs, ys := make([]float64, 100), make([]float64, 100)
	for i := range xs {
		xs[i], ys[i] = float64(1-i%2), float64(i) // x 1, 0, 1, 0, …; y the row
	}

	got := flat(mustDown(t, xs, ys, Domain{0, 1}, 2))
	if want := []Point{{0, 1}, {0, 99}, {1, 0}, {1, 98}}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestDownsampleBadDomain(t *testing.T) {
	t.Parallel()

	xs, ys := []float64{0, 1, 2, 3, 4}, []float64{1, 2, 3, 4, 5}
	for _, d := range []Domain{{math.NaN(), 4}, {0, math.Inf(1)}, {4, 0}} {
		l, err := Downsample(xs, ys, d, 10)
		if !errors.Is(err, ErrBadDomain) || len(l.Segments) != 0 || l.Read != 5 {
			t.Errorf("%+v: %+v, %v", d, l, err)
		}
	}

	var b Builder
	b.Add(1, 1)

	if l, err := b.Downsample(Domain{0, 2}, 4); err != nil || l.Truncated || len(flat(l)) != 1 {
		t.Errorf("Builder.Downsample under the cap: %+v, %v", l, err)
	}
}

func TestDownsampleGaps(t *testing.T) {
	t.Parallel()

	nan := math.NaN()
	xs := []float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	d := Domain{0, 9}

	// A gap between columns breaks the line.
	l := mustDown(t, xs, []float64{1, 1, 1, 1, nan, 1, 1, 1, 1, 1}, d, 10)
	if len(l.Segments) != 2 || len(l.Segments[0]) != 4 || len(l.Segments[1]) != 5 {
		t.Errorf("gap between columns: %v", l.Segments)
	}

	// A gap inside one column is absorbed.
	l = mustDown(t, xs, []float64{1, 1, nan, 1, 1, 1, 1, 1, 1, 1}, d, 2)
	if len(l.Segments) != 1 {
		t.Errorf("gap inside a column: %v", l.Segments)
	}

	// Leading, trailing and non-finite x gaps make no empty segments.
	l = mustDown(t, []float64{nan, 0, 1, math.Inf(1), 2, 3}, []float64{1, nan, 2, 3, 4, nan}, Domain{0, 3}, 4)
	if len(l.Segments) != 2 || !slices.Equal(l.Segments[0], []Point{{1, 2}}) || !slices.Equal(l.Segments[1], []Point{{2, 4}}) {
		t.Errorf("edge gaps: %v", l.Segments)
	}

	if l := mustDown(t, xs, slices.Repeat([]float64{nan}, 10), d, 5); len(l.Segments) != 0 {
		t.Errorf("all NaN: %v", l.Segments)
	}

	if l := mustDown(t, xs, []float64{1, 2}, d, 5); l.Read != 2 || len(flat(l)) != 2 {
		t.Errorf("uneven lengths: %+v", l)
	}
}

func TestDownsampleBounds(t *testing.T) {
	t.Parallel()

	var b Builder
	for i := range MaxInputPoints {
		if !b.Add(float64(i), float64(i%7)) {
			t.Fatalf("Add refused point %d under the cap", i)
		}
	}

	xs, ys := b.Series()

	l := mustDown(t, xs, ys, Domain{0, MaxInputPoints}, MaxColumns)
	if l.Truncated || l.Read != MaxInputPoints {
		t.Errorf("at the cap: %+v", l.Read)
	}

	if b.Add(1, 1) || b.Refused() != 1 {
		t.Errorf("Add over the cap: refused %d", b.Refused())
	}

	if bl, err := b.Downsample(Domain{0, MaxInputPoints}, 100); err != nil || !bl.Truncated {
		t.Errorf("a Builder that refused points: truncated %v, %v", bl.Truncated, err)
	}

	l = mustDown(t, append(xs, 1), append(ys, 1), Domain{0, MaxInputPoints}, 100)
	if !l.Truncated || l.Read != MaxInputPoints {
		t.Errorf("over the cap: read %d, truncated %v", l.Read, l.Truncated)
	}

	// Output bound, with a gap after every point.
	r := rand.New(rand.NewPCG(9, 10))
	gx, gy := make([]float64, MaxInputPoints), make([]float64, MaxInputPoints)

	for i := range gx {
		gx[i], gy[i] = r.Float64(), r.Float64()
		if i%2 == 1 {
			gy[i] = math.NaN()
		}
	}

	for _, cols := range []int{-1, 0, 1, 100, MaxColumns, MaxColumns + 1} {
		l := mustDown(t, gx, gy, Domain{0.1, 0.9}, cols)
		c := min(max(cols, 1), MaxColumns)

		if p := len(flat(l)); p > 4*(c+2) || len(l.Segments) > c+2 {
			t.Errorf("%d columns: %d points in %d segments", cols, p, len(l.Segments))
		}
	}
}
