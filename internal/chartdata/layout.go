package chartdata

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/numfmt"
)

// NearestX is the drawn X value nearest x across all series (Continuous
// only; ties go to the smaller X). O(series · log points).
func (c *Chart) NearestX(x float64) (float64, bool) {
	if c.X.Class != Continuous || math.IsNaN(x) {
		return 0, false
	}

	best, found := 0.0, false

	consider := func(v float64) {
		d, bd := math.Abs(v-x), math.Abs(best-x)
		if math.IsInf(d, 0) || math.IsInf(bd, 0) {
			// A distance overflows (points near ±MaxFloat64): compare
			// halves, which are exact at that magnitude.
			d, bd = math.Abs(v/2-x/2), math.Abs(best/2-x/2)
		}

		if !found || d < bd || d == bd && v < best {
			best, found = v, true
		}
	}

	for _, s := range c.Series {
		i, _ := slices.BinarySearchFunc(s.Points, x, func(p chart.Point, x float64) int { return cmp.Compare(p.X, x) })
		if i < len(s.Points) {
			consider(s.Points[i].X)
		}

		if i > 0 {
			consider(s.Points[i-1].X)
		}
	}

	return best, found
}

// ValuesAt appends to dst[:0] each series' aggregated value at exactly x
// (NaN where a series has none), in legend order. On a Band chart x is a
// group index. O(series · log points).
func (c *Chart) ValuesAt(x float64, dst []float64) []float64 {
	dst = dst[:0]

	for _, s := range c.Series {
		v := math.NaN()

		if c.X.Class == Band {
			if g := int(x); float64(g) == x && g >= 0 && g < len(s.Values) {
				v = s.Values[g]
			}
		} else if i, ok := slices.BinarySearchFunc(s.Points, x, func(p chart.Point, x float64) int { return cmp.Compare(p.X, x) }); ok {
			v = s.Points[i].Y
		}

		dst = append(dst, v)
	}

	return dst
}

// Share is series' part of Band group g's distribution: the size of its
// value as a fraction of the group's Abs (0.25 is 25%). The shares of a
// group add up to 1 whatever their signs; a negative value's share is
// its size, and its sign shows in the value and the bar. 0 when every
// value there is 0, NaN where the series has none. O(1).
func (c *Chart) Share(series, g int) float64 {
	return math.Abs(c.signedShare(series, g))
}

// TotalShare is Band group g's whole: 1 (100%), 0 when every value there
// is 0 or it has none, NaN outside the groups. O(1).
func (c *Chart) TotalShare(g int) float64 {
	switch {
	case g < 0 || g >= len(c.Groups):
		return math.NaN()
	case c.Groups[g].Abs > 0:
		return 1
	}

	return 0
}

// signedShare is series' value in Band group g over the group's Abs,
// negative for a negative value: the height a 100% bar draws.
func (c *Chart) signedShare(series, g int) float64 {
	if series < 0 || series >= len(c.Series) || g < 0 || g >= len(c.Groups) || g >= len(c.Series[series].Values) {
		return math.NaN()
	}

	switch v, abs := c.Series[series].Values[g], c.Groups[g].Abs; {
	case !finite(v):
		return math.NaN()
	case c.Groups[g].scaledAbs > 0:
		return (v / math.MaxFloat64) / c.Groups[g].scaledAbs
	case abs == 0:
		return 0
	default:
		return v / abs
	}
}

// BarValue is what series draws in Band group g: on the Percent scale
// its Share, below zero for a negative value; else its value (NaN where
// it has none). O(1).
func (c *Chart) BarValue(series, g int) float64 {
	if c.Scale == Percent {
		return c.signedShare(series, g)
	}

	if series < 0 || series >= len(c.Series) || g < 0 || g >= len(c.Series[series].Values) {
		return math.NaN()
	}

	return c.Series[series].Values[g]
}

// Segment is one series' part of a stacked bar.
type Segment struct {
	Series int
	// Lo and Hi are in drawn units (BarValue): shares on the Percent
	// scale, else data units. Positives stack up from 0, negatives down.
	Lo, Hi float64
}

// Stack is group g's segments bottom to top in stack order (legend
// order), plus the group total in data units (not a share, also on the
// Percent scale); series without a value there have no segment. Stacked
// only. O(series).
func (c *Chart) Stack(g int, dst []Segment) ([]Segment, float64) {
	dst = dst[:0]
	if c.Kind != Stacked || g < 0 || g >= len(c.Groups) {
		return dst, 0
	}

	up, down, total := 0.0, 0.0, 0.0

	for k, s := range c.Series {
		if !finite(s.Values[g]) {
			continue
		}

		total += s.Values[g]
		v := c.BarValue(k, g)

		if v >= 0 {
			dst = append(dst, Segment{Series: k, Lo: up, Hi: up + v})
			up += v
		} else {
			dst = append(dst, Segment{Series: k, Lo: down + v, Hi: down})
			down += v
		}
	}

	return dst, total
}

// linesChunk is how many points Lines copies for chart.Downsample at a
// time (1 MiB of buffers), whatever the series' length.
const linesChunk = 1 << 16

// Lines is each series downsampled to columns pixel columns with
// chart.Downsample (Band lines use x = group index). downsampled reports
// whether any series had more points than columns. A long series is
// downsampled a chunk of linesChunk points at a time into one line, so
// Lines holds 1 MiB of buffers besides the lines it returns (at most 4 ×
// (columns + 2) points per series, plus 4 per chunk). Proportional to
// the points: off the main thread.
func (c *Chart) Lines(ctx context.Context, columns int) (lines []chart.Line, downsampled bool, err error) {
	xs, ys := make([]float64, 0, linesChunk), make([]float64, 0, linesChunk)

	for _, s := range c.Series {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}

		n := len(s.Points)
		if c.X.Class == Band {
			n = len(s.Values)
		}

		downsampled = downsampled || n > columns

		l, err := c.line(&s, xs, ys, columns)
		if err != nil {
			return nil, false, err
		}

		lines = append(lines, l)
	}

	return lines, downsampled, nil
}

type chunkSpan struct {
	sawGapBeforeFirst bool
	sawFinite         bool
	firstCol          int
	lastCol           int
	gapAfterLast      bool
}

func fillLineChunk(pts []chart.Point, xs, ys []float64, domain chart.Domain, cols int) ([]float64, []float64, chunkSpan) {
	var sp chunkSpan

	for _, p := range pts {
		xs, ys = append(xs, p.X), append(ys, p.Y)

		if !finite(p.X) || !finite(p.Y) {
			if !sp.sawFinite {
				sp.sawGapBeforeFirst = true
			} else {
				sp.gapAfterLast = true
			}

			continue
		}

		col := pointCol(p.X, domain, cols)
		if !sp.sawFinite {
			sp.sawFinite = true
			sp.firstCol = col
		}

		sp.lastCol = col
		sp.gapAfterLast = false
	}

	return xs, ys, sp
}

// line downsamples one series through the xs, ys buffers.
func (c *Chart) line(s *Series, xs, ys []float64, columns int) (chart.Line, error) {
	if c.X.Class == Band {
		xs, ys = xs[:0], ys[:0]
		for g, v := range s.Values {
			xs, ys = append(xs, float64(g)), append(ys, v)
		}

		l, err := chart.Downsample(xs, ys, c.XDomain, columns)
		if err != nil {
			return l, fmt.Errorf("chartdata: lines: %w", err)
		}

		return l, nil
	}

	cols := min(max(columns, 1), chart.MaxColumns)

	var (
		line         chart.Line
		hasLast      bool
		lastCol      int
		gapSinceLast bool
	)

	for lo := 0; lo < len(s.Points); lo += linesChunk {
		var sp chunkSpan
		xs, ys, sp = fillLineChunk(s.Points[lo:min(lo+linesChunk, len(s.Points))], xs[:0], ys[:0], c.XDomain, cols)

		l, err := chart.Downsample(xs, ys, c.XDomain, columns)
		if err != nil {
			return line, fmt.Errorf("chartdata: lines: %w", err)
		}

		line.Read += l.Read
		if len(l.Segments) == 0 {
			if sp.sawGapBeforeFirst {
				gapSinceLast = true
			}

			continue
		}

		parts := l.Segments
		if len(line.Segments) > 0 && hasLast && ((!gapSinceLast && !sp.sawGapBeforeFirst) || sp.firstCol == lastCol) {
			n := len(line.Segments) - 1
			line.Segments[n] = append(line.Segments[n], parts[0]...)
			parts = parts[1:]
		}

		line.Segments = append(line.Segments, parts...)
		hasLast = true
		lastCol = sp.lastCol
		gapSinceLast = sp.gapAfterLast
	}

	return line, nil
}

func pointCol(x float64, d chart.Domain, n int) int {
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

	span := d.Max/2 - d.Min/2
	if span == 0 {
		return 0
	}

	return min(int((x/2-d.Min/2)/span*float64(n)), n-1)
}

// HeatValues are the finite cell values of a Heatmap, for colorscale.
// O(cells), at most MaxHeatCols × MaxHeatRows.
func (c *Chart) HeatValues() []float64 {
	if c.Kind != Heatmap {
		return nil
	}

	var vs []float64

	for _, s := range c.Series {
		for _, v := range s.Values {
			if finite(v) {
				vs = append(vs, v)
			}
		}
	}

	return vs
}

// FormatX is the hover header of an X value on a Continuous chart:
// TIMESTAMP in the build's location ("2006-01-02 15:04:05 MST", with a
// fraction when not zero), DATE, DATETIME and TIME as civil values,
// numbers in the X column's format. Band charts show Groups[g].Label.
func (c *Chart) FormatX(v float64) string { return formatX(v, c.xType, c.loc, c.xFormat) }

// FormatY is v in series' format, for values that are not one of the
// chart's own (axis ticks, legend anchors); "—" for NaN. A value of an
// INT64 or decimal series is rounded to the 15 significant digits a
// float64 carries; FLOAT64 shows as it is. Hover values use FormatAt.
func (c *Chart) FormatY(series int, v float64) string {
	if math.IsNaN(v) {
		return "—"
	}

	f, k := numfmt.Number(), yFloat
	if series >= 0 && series < len(c.Series) {
		f, k = c.Series[series].Format, c.Series[series].kind
	}

	s, err := f.Format(numfmt.Float(v))
	if k.exactKind() {
		s, err = roundedText(f, v)
	}

	if err != nil {
		return strconv.FormatFloat(v, 'g', -1, 64)
	}

	return s
}

// FormatAt is series' aggregated value at x as hover shows it: x is a
// group index on a Band chart, a point's X on a Continuous one (see
// NearestX). INT64 and decimal values show their exact digits; when a
// sum overflowed or a decimal did not fit the exact form, the float64
// stands in, rounded to 15 significant digits after "≈". "—" where the
// series has no value. O(log points).
func (c *Chart) FormatAt(series int, x float64) string {
	if series < 0 || series >= len(c.Series) {
		return "—"
	}

	s := &c.Series[series]
	i, ok := -1, false

	if c.X.Class == Band {
		if g := int(x); float64(g) == x && g >= 0 {
			i, ok = g, g < len(s.Values)
		}
	} else {
		i, ok = slices.BinarySearchFunc(s.Points, x, func(p chart.Point, x float64) int { return cmp.Compare(p.X, x) })
	}

	if !ok {
		return "—"
	}

	v := s.valueAt(i, c.X.Class == Band)
	if !s.exact {
		return c.FormatY(series, v.f)
	}

	return formatValue(s.Format, v, s.kind)
}

// AxisFormat is the Y axis' format: Percent on the Percent scale, else
// the format every drawn series shares (SeriesFormat).
func (c *Chart) AxisFormat() numfmt.Spec {
	if c.Scale == Percent {
		return numfmt.Percent()
	}

	return c.SeriesFormat()
}

// FormatShare is a Share as hover shows it, as a percentage with at most
// two decimals; "—" for NaN.
func (c *Chart) FormatShare(v float64) string {
	if math.IsNaN(v) {
		return "—"
	}

	s, err := numfmt.Percent().Format(numfmt.Float(v))
	if err != nil {
		return strconv.FormatFloat(v*100, 'g', -1, 64) + "%"
	}

	return s
}

// FormatTotal formats a value that is not one of the chart's own, as a
// stacked bar's total, in the format the drawn series share, else as a
// plain number.
func (c *Chart) FormatTotal(v float64) string {
	if len(c.Series) > 0 && c.SeriesFormat() == c.Series[0].Format {
		return c.FormatY(0, v)
	}

	return c.FormatY(-1, v)
}

// SeriesFormat is the format every drawn series shares, else Number.
func (c *Chart) SeriesFormat() numfmt.Spec {
	if len(c.Series) == 0 {
		return numfmt.Number()
	}

	f := c.Series[0].Format
	for _, s := range c.Series[1:] {
		if s.Format != f {
			return numfmt.Number()
		}
	}

	return f
}

// gapParts is the gap between bar groups: one part in gapParts of a
// group's step (a fifth), kept as a whole number so that bars of exactly
// MinBarPx come out exact.
const gapParts = 5

// Bands lays out the groups of a Band chart across a plot width.
type Bands struct {
	N, Shown  int     // groups, groups that fit with bars ≥ MinBarPx
	Step      float64 // px per group
	BarW, Gap float64 // one bar; space between groups
	PerGroup  int     // bars per group (1 for Stacked, Line and Heatmap)

	cells bool // heatmap: the groups are columns of cells
}

// Bands lays out c's groups across widthPx. Bars and stacked bars leave
// a fifth of each step between groups; lines and heatmap cells use the
// whole step. When bars would be narrower than MinBarPx only the first
// Shown groups are laid out (see Bands.Note); lines always show every
// group. O(1).
func (c *Chart) Bands(widthPx float64) Bands {
	b := Bands{N: len(c.Groups), PerGroup: 1, cells: c.Kind == Heatmap}
	if b.N == 0 || !(widthPx > 0) || math.IsInf(widthPx, 0) {
		return b
	}

	gapped := false

	switch c.Kind {
	case Bar:
		b.PerGroup, gapped = max(len(c.Series), 1), true
	case Stacked:
		gapped = true
	case Line, Heatmap:
	}

	b.Shown = b.N

	if c.Kind != Line {
		need := float64(b.PerGroup) * MinBarPx // px per group with bars of MinBarPx
		if gapped {
			need = need * gapParts / (gapParts - 1)
		}

		b.Shown = int(min(float64(b.N), math.Floor(widthPx/need)))
	}

	if b.Shown == 0 {
		return b
	}

	b.Step = widthPx / float64(b.Shown)
	if gapped {
		b.Gap = b.Step / gapParts
	}

	b.BarW = (b.Step - b.Gap) / float64(b.PerGroup)

	return b
}

// At is the group under px, ok false outside the laid-out groups: group
// g holds [g·Step, (g+1)·Step), computed as Bar computes its edges, so
// Bar(g, 0)'s left edge is in g whatever px/Step rounds to. O(1).
func (b Bands) At(px float64) (group int, ok bool) {
	if b.Shown <= 0 || !(b.Step > 0) || !(px >= 0) {
		return 0, false
	}

	q := px / b.Step
	if !(q < float64(b.Shown)+1) {
		return 0, false
	}

	g := int(q)

	switch {
	case px < float64(g)*b.Step:
		g--
	case px >= float64(g+1)*b.Step:
		g++
	}

	if g < 0 || g >= b.Shown {
		return 0, false
	}

	return g, true
}

// Bar is the horizontal extent of bar bar of group group. O(1).
func (b Bands) Bar(group, bar int) (x0, x1 float64) {
	x0 = float64(group)*b.Step + b.Gap/2 + float64(bar)*b.BarW

	return x0, x0 + b.BarW
}

// Note is NoteNarrowBars when not every group fits.
func (b Bands) Note() (Note, bool) {
	if b.Shown >= b.N {
		return Note{}, false
	}

	what := "bars"
	if b.cells {
		what = "columns of cells"
	}

	return Note{NoteNarrowBars, fmt.Sprintf("Showing %s of %s %s (%g px each)", count(int64(b.Shown)), count(int64(b.N)), what, MinBarPx)}, true
}

// Rect is a rectangle in flipped coordinates (origin top-left).
type Rect struct{ X, Y, W, H float64 }

// boxGap is the room between the pointer and a hover box.
const boxGap = 12

// PlaceBox is where a hover box of size w×h goes for a pointer at
// (x, y): to the right of x with a 12 pt gap, flipped to the left when it
// would cross plot's right edge (and kept inside its left edge), and
// centred on y but clamped inside plot vertically. O(1).
func PlaceBox(x, y, w, h float64, plot Rect) Rect {
	r := Rect{X: x + boxGap, Y: y - h/2, W: w, H: h}

	if r.X+w > plot.X+plot.W {
		r.X = max(x-boxGap-w, plot.X)
	}

	r.Y = max(min(r.Y, plot.Y+plot.H-h), plot.Y)

	return r
}
