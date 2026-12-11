package chart

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
)

// MaxColumns caps the pixel columns of Downsample (an 8K-wide plot at 1×
// or a 4K one at 2×); its output is at most 4 × (MaxColumns + 2) points.
const MaxColumns = 8192

// ErrBadDomain reports an x domain that is not finite or has Min > Max.
var ErrBadDomain = errors.New("chart: invalid x domain")

// Point is a data point in data units.
type Point struct{ X, Y float64 }

// Line is a downsampled series ready to draw.
type Line struct {
	Segments [][]Point // in x order; a new segment starts after each gap
	Read     int       // input points used
	// Truncated reports a series of more than MaxInputPoints points,
	// whether Downsample was handed them or a Builder refused them
	// (Builder.Downsample). It is the one flag the view checks to say
	// "Chart shows the first 1,048,576 rows".
	Truncated bool
}

// Builder collects a series up to MaxInputPoints, off the main thread.
type Builder struct {
	xs, ys  []float64
	refused int
}

// Add appends a point; it returns false once the builder is full, and the
// caller stops reading rows.
func (b *Builder) Add(x, y float64) bool {
	if len(b.xs) >= MaxInputPoints {
		b.refused++

		return false
	}

	b.xs, b.ys = append(b.xs, x), append(b.ys, y)

	return true
}

// Refused counts the points Add turned away.
func (b *Builder) Refused() int { return b.refused }

// Downsample is Downsample of the collected series, with Truncated also
// set when Add refused points. The builder must not be used afterwards.
func (b *Builder) Downsample(x Domain, columns int) (Line, error) {
	l, err := Downsample(b.xs, b.ys, x, columns)
	l.Truncated = l.Truncated || b.refused > 0

	return l, err
}

// Series returns the collected points, shared rather than copied; the
// builder must not be used afterwards.
func (b *Builder) Series() (xs, ys []float64) { return b.xs, b.ys }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// bucket holds the M4 picks of one pixel column, as positions in walk
// order.
type bucket struct {
	col                 int
	first, last, lo, hi int
	loY, hiY            float64
	used                bool
}

func (b *bucket) add(k int, y float64) {
	if !b.used {
		*b = bucket{col: b.col, first: k, last: k, lo: k, hi: k, loY: y, hiY: y, used: true}

		return
	}

	b.last = k
	if y < b.loY {
		b.lo, b.loY = k, y
	}

	if y > b.hiY {
		b.hi, b.hiY = k, y
	}
}

// picks lists the bucket's positions in walk order without repeats.
func (b *bucket) picks() []int {
	ks := []int{b.first, b.lo, b.hi, b.last}
	slices.Sort(ks)

	return slices.Compact(ks)
}

// columnOf maps x to its pixel column; points left of the domain share
// column -1 and points right of it column n, so a line entering or
// leaving the view keeps its direction.
func columnOf(x float64, d Domain, n int) int {
	switch {
	case x < d.Min:
		return -1
	case x > d.Max:
		return n
	}

	if span := d.Max - d.Min; !math.IsInf(span, 0) {
		if span == 0 {
			return 0
		}

		return min(int((x-d.Min)/span*float64(n)), n-1)
	}

	span := d.Max/2 - d.Min/2 // halves: the span may overflow
	if span == 0 {
		return 0
	}

	return min(int((x/2-d.Min/2)/span*float64(n)), n-1)
}

// walkOrder is nil when the finite x values never decrease (walk rows as
// they are), and otherwise the rows with finite x sorted by x, stable.
func walkOrder(xs []float64) []int32 {
	prev := math.Inf(-1)
	sorted := true

	for _, x := range xs {
		if finite(x) {
			if x < prev {
				sorted = false

				break
			}

			prev = x
		}
	}

	if sorted {
		return nil
	}

	idx := make([]int32, 0, len(xs))
	for i, x := range xs {
		if finite(x) {
			idx = append(idx, int32(i))
		}
	}

	slices.SortStableFunc(idx, func(a, b int32) int { return cmp.Compare(xs[a], xs[b]) })

	return idx
}

// Downsample reduces a line series to what x's pixel columns can show
// (M4: the first, last, lowest and highest point of each column), so the
// drawn line matches the full series and keeps every extreme.
//
// A point with a non-finite x or y (NULL, NaN, ±Inf) is a gap: the line
// breaks between finite points in different columns with a gap between
// them, and a gap inside one column, narrower than a pixel, is absorbed.
// Unordered x is sorted (stable) first; then only non-finite y are gaps.
//
// It reads at most MaxInputPoints (setting Truncated beyond) and clamps
// columns to [1, MaxColumns]. A non-finite or reversed x domain is
// ErrBadDomain, with an empty line. It is proportional to the input: call
// it off the main thread.
func Downsample(xs, ys []float64, x Domain, columns int) (Line, error) {
	n := min(len(xs), len(ys))
	line := Line{Read: min(n, MaxInputPoints), Truncated: n > MaxInputPoints}

	if !x.valid() {
		return line, fmt.Errorf("%w: [%v, %v]", ErrBadDomain, x.Min, x.Max)
	}

	xs, ys = xs[:line.Read], ys[:line.Read]
	columns = min(max(columns, 1), MaxColumns)

	order := walkOrder(xs)
	row := func(k int) int { return k }

	count := len(xs)
	if order != nil {
		row, count = func(k int) int { return int(order[k]) }, len(order)
	}

	var (
		seg []Point
		cur bucket
		gap bool
	)

	flush := func() {
		for _, k := range cur.picks() {
			seg = append(seg, Point{xs[row(k)], ys[row(k)]})
		}
	}

	for k := range count {
		i := row(k)
		if !finite(xs[i]) || !finite(ys[i]) {
			gap = gap || cur.used

			continue
		}

		c := columnOf(xs[i], x, columns)
		if cur.used && c != cur.col {
			flush()

			if gap {
				line.Segments, seg = append(line.Segments, seg), nil
			}

			cur = bucket{}
		}

		gap, cur.col = false, c
		cur.add(k, ys[i])
	}

	if cur.used {
		flush()
	}

	if len(seg) > 0 {
		line.Segments = append(line.Segments, seg)
	}

	return line, nil
}
