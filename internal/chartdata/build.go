package chartdata

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// Options are what Build needs beyond the table.
type Options struct {
	Loaded   int64          // rows the grid holds now
	Total    int64          // result rows when known, else 0
	Complete bool           // no more rows will arrive
	Loc      *time.Location // TIMESTAMP axis and labels (nil: time.Local)
	// Format is a numeric column's number format (nil, or the zero Spec:
	// numfmt.Number()). The column-format feature plugs in here.
	Format func(column string) numfmt.Spec
}

func (o Options) format(column string) numfmt.Spec {
	if o.Format == nil {
		return numfmt.Number()
	}

	return o.Format(column)
}

// Chart is a built chart. It holds no reference to the grid and is never
// modified after Build, so the main thread may read it while the next
// one builds. It shares its table's chart memory (its points are counted
// there): Release it when it is no longer shown.
type Chart struct {
	Kind    Kind
	Scale   Scale
	X       XInfo
	Groups  []Group      // Band: in display order; Continuous: nil
	XDomain chart.Domain // Continuous: data range; Band: [-0.5, len(Groups)-0.5]
	YDomain chart.Domain // drawn values; Bar/Stacked include 0; Log10 positive only
	HasY    bool         // false: no finite value to draw (message, no axes)
	Series  []Series     // legend order (total, largest first)
	Notes   []Note
	Rows    RowCount

	xType   string
	loc     *time.Location
	xFormat numfmt.Spec
	mem     *hold
}

// XInfo describes the X column of a chart.
type XInfo struct {
	Name, Type string
	Class      XClass
	Axis       chart.AxisKind // valid when the X type is a number or time
	Category   bool           // X type is neither number nor time (Y order allowed)
	Descending bool           // XDesc on a Continuous axis: the view flips it
}

// Group is one X slot of a Band chart.
type Group struct {
	Label string  // ≤ MaxLabelBytes, clipped with "…"
	Value float64 // X value for number/time groups; NaN for categories
	Total float64 // across drawn series (Y order)
}

// Series is one drawn series.
type Series struct {
	Name   string // "revenue", "BR", or "revenue · BR"
	Y      string // the Y column
	Key    string // breakdown label, "" without breakdown
	Format numfmt.Spec
	Total  float64       // sum of the series' raw values (Count: count): the rank
	Values []float64     // Band: one per group, NaN where none
	Points []chart.Point // Continuous: aggregated, X ascending, distinct X

	kind  yKind
	exact bool    // ex and st hold each value's exact form (INT64, decimals)
	ex    []int64 // the exact value (units of 10^-9 for decimals)
	st    []uint8 // stExact or stApprox
}

// put appends a Band value.
func (s *Series) put(v out) {
	s.Values = append(s.Values, v.f)
	s.putExact(v)
}

// putPoint appends a Continuous point.
func (s *Series) putPoint(x float64, v out) {
	s.Points = append(s.Points, chart.Point{X: x, Y: v.f})
	s.putExact(v)
}

func (s *Series) putExact(v out) {
	if s.exact {
		s.ex, s.st = append(s.ex, v.i), append(s.st, v.state)
	}
}

// valueAt is the i-th value (group or point) with its exact form.
func (s *Series) valueAt(i int, band bool) out {
	v := out{f: math.NaN()}

	switch {
	case band && i < len(s.Values):
		v.f = s.Values[i]
	case !band && i < len(s.Points):
		v.f = s.Points[i].Y
	default:
		return v
	}

	if s.exact {
		v.i, v.state = s.ex[i], s.st[i]
	}

	return v
}

// RowCount reports the rows behind a chart.
type RowCount struct {
	Charted, Loaded, Total int64 // Total 0: unknown
	Complete               bool
}

// Release lets the chart's memory return to the chart budget once its
// table and the other charts built from it are released too. The chart
// stays readable. It is idempotent and safe from any goroutine.
func (c *Chart) Release() {
	if c.mem != nil {
		c.mem.drop()
	}
}

// errOtherColumns reports a table built for other columns than r.
var errOtherColumns = errors.New("chartdata: the table reads other columns than the picks resolve to")

// Build aggregates t into a chart for r. Proportional to t.Rows(): off
// the main thread; ctx is checked between passes. Besides the chart
// memory its table holds, it uses transient memory of 4 bytes per row
// and at most MaxHeatRows × MaxCategories band accumulators.
func Build(ctx context.Context, t *Table, r Resolved, o Options) (*Chart, error) {
	if r.NoChart != "" {
		return nil, fmt.Errorf("chartdata: nothing to chart: %s", r.NoChart)
	}

	if t.g == nil || !t.Matches(t.g, r) || !fits(r, len(t.g.Columns())) {
		return nil, errOtherColumns
	}

	if t.freeIfReleased() {
		return nil, ErrReleased
	}

	b := newBuilder(t, r, o)

	for _, pass := range []func(context.Context) error{b.groups, b.rank, b.aggregate} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		if err := pass(ctx); err != nil {
			return nil, err
		}
	}

	c := b.finish()
	c.mem = t.mem.share()
	runtime.AddCleanup(c, (*hold).drop, c.mem)

	if t.freeIfReleased() { // released while it built: the chart holds nothing
		c.Release()

		return nil, ErrReleased
	}

	return c, nil
}

// builder holds Build's passes over one table.
type builder struct {
	t   *Table
	r   Resolved
	o   Options
	p   Picks
	c   *Chart
	nb  int     // breakdown values (1 without breakdown)
	grp []int32 // Band: each row's group, -1 when left out

	// Band groups before ordering: number X values or category codes.
	gValue []float64
	gLabel []string

	kidx  []int16 // series id → kept series, -1
	kept  []int   // kept series ids, legend order
	extra int     // series with values not kept

	noX, badX, overCat, overBk, logSkipped int64
}

func newBuilder(t *Table, r Resolved, o Options) *builder {
	if o.Loc == nil {
		o.Loc = time.Local
	}

	b := &builder{t: t, r: r, o: o, p: r.Picks, nb: 1}
	if t.bi >= 0 {
		b.nb = max(len(t.bDict.labels), 1)
	}

	axis, err := chart.ColumnAxis(t.xcol.Type)
	b.c = &Chart{
		Kind: r.Picks.Kind, Scale: r.Picks.Scale,
		X: XInfo{
			Name: t.xcol.Name, Type: t.xcol.Type, Class: r.Class, Axis: axis, Category: err != nil,
			Descending: r.Class == Continuous && r.Picks.Order == XDesc,
		},
		xType: t.xcol.Type, loc: o.Loc, xFormat: o.format(t.xcol.Name),
		Rows: RowCount{Charted: t.n, Loaded: o.Loaded, Total: o.Total, Complete: o.Complete},
	}

	return b
}

// skipValue reports whether a non-NULL value is left out: Count counts
// every one, the other aggregations skip NaN, and a log scale skips
// zero and negative values (then counted).
func (b *builder) skipValue(v num, tally bool) bool {
	if b.p.Agg == Count {
		return false
	}

	if math.IsNaN(v.f) {
		return true
	}

	if b.p.Scale == Log10 && v.f <= 0 {
		if tally {
			b.logSkipped++
		}

		return true
	}

	return false
}

// rowKept reports whether row i is charted, counting rows left out when
// tally is set: no X, an X or breakdown value past its cap.
func (b *builder) rowKept(i int, tally bool) bool {
	t := b.t

	if t.bi >= 0 && t.bk[i] == codeOver {
		if tally {
			b.overBk++
		}

		return false
	}

	if b.grp != nil {
		return b.grp[i] >= 0
	}

	if !finite(t.xs[i]) {
		if tally {
			b.countBadX(t.xs[i])
		}

		return false
	}

	return true
}

// countBadX counts a row left out for its X: NULL, or a value with no
// place on the axis (±Inf, NaN, unparsable text).
func (b *builder) countBadX(x float64) {
	if isNullX(x) {
		b.noX++
	} else {
		b.badX++
	}
}

func (b *builder) bkOf(i int) int {
	if b.t.bi < 0 {
		return 0
	}

	return int(b.t.bk[i])
}

// groups assigns each row its Band group (Continuous charts skip it).
func (b *builder) groups(context.Context) error {
	if b.r.Class != Band {
		return nil
	}

	t := b.t
	b.grp = make([]int32, t.n)

	if !t.xNum {
		b.gLabel = t.xDict.labels
		for i, c := range t.xg {
			b.grp[i] = c
			b.countGroupless(i, c)
		}

		return nil
	}

	b.numberGroups()

	return nil
}

func (b *builder) countGroupless(i int, c int32) {
	if b.t.bi >= 0 && b.t.bk[i] == codeOver {
		b.grp[i] = -1 // counted by rowKept

		return
	}

	switch c {
	case codeNull:
		b.noX++
	case codeOver:
		b.overCat++
	}
}

// numberGroups makes one group per distinct number or time X value,
// at most MaxCategories of them in sort order (the largest for XDesc).
func (b *builder) numberGroups() {
	t := b.t
	distinct := make([]float64, 0, t.n)

	for i, x := range t.xs {
		if finite(x) && (t.bi < 0 || t.bk[i] != codeOver) {
			distinct = append(distinct, x)
		}
	}

	slices.Sort(distinct)
	distinct = slices.Compact(distinct)

	if len(distinct) > MaxCategories {
		if b.p.Order == XDesc {
			distinct = distinct[len(distinct)-MaxCategories:]
		} else {
			distinct = distinct[:MaxCategories]
		}
	}

	b.gValue = slices.Clip(distinct)
	b.gLabel = make([]string, len(distinct))

	for g, v := range distinct {
		b.gLabel[g] = formatX(v, t.xcol.Type, b.o.Loc, b.c.xFormat)
	}

	for i, x := range t.xs {
		b.grp[i] = -1

		switch {
		case t.bi >= 0 && t.bk[i] == codeOver: // counted by rowKept
		case !finite(x):
			b.countBadX(x)
		default:
			if g, ok := slices.BinarySearch(distinct, x); ok {
				b.grp[i] = int32(g) //nolint:gosec // g < MaxCategories
			} else {
				b.overCat++
			}
		}
	}
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// seriesName is "revenue" without breakdown, "BR" with one Y column and
// "revenue · BR" otherwise.
func (b *builder) seriesName(id int) string {
	y := b.t.ycols[id/b.nb].Name
	if b.t.bi < 0 {
		return y
	}

	key := b.t.bDict.labels[id%b.nb]
	if len(b.t.ycols) == 1 {
		return key
	}

	return y + " · " + key
}

// tally sums each series' drawn values (Count: counts them) for the
// ranking and marks the series that have any.
func (b *builder) tally(totals []float64, has []bool) {
	t := b.t

	for i := range int(t.n) {
		if !b.rowKept(i, true) {
			continue
		}

		bk := b.bkOf(i)

		for j := range t.ycols {
			v, ok := t.yv[j].at(i)
			if !ok || b.skipValue(v, false) {
				continue
			}

			id := j*b.nb + bk
			has[id] = true

			if b.p.Agg == Count {
				totals[id]++
			} else {
				totals[id] += v.f
			}
		}
	}
}

// rank sums each tracked series and keeps the largest MaxSeries
// (Heatmap: MaxHeatRows), ties by name.
func (b *builder) rank(context.Context) error {
	ids := len(b.t.ycols) * b.nb
	totals := make([]float64, ids)
	has := make([]bool, ids)
	b.tally(totals, has)

	var cands []int

	for id, ok := range has {
		if ok {
			cands = append(cands, id)
		}
	}

	slices.SortFunc(cands, func(x, y int) int {
		if c := cmp.Compare(totals[y], totals[x]); c != 0 {
			return c
		}

		return cmp.Compare(b.seriesName(x), b.seriesName(y))
	})

	limit := MaxSeries
	if b.p.Kind == Heatmap {
		limit = MaxHeatRows
	}

	b.kept = cands[:min(len(cands), limit)]
	b.extra = len(cands) - len(b.kept)
	b.kidx = make([]int16, ids)

	for id := range b.kidx {
		b.kidx[id] = -1
	}

	b.c.Series = make([]Series, len(b.kept))

	for k, id := range b.kept {
		b.kidx[id] = int16(k)
		b.c.Series[k] = b.newSeries(id, totals[id])
	}

	return nil
}

func (b *builder) newSeries(id int, total float64) Series {
	y := b.t.ycols[id/b.nb].Name
	s := Series{Name: b.seriesName(id), Y: y, Total: total, Format: numfmt.Number(), kind: b.t.yv[id/b.nb].kind}
	s.exact = s.kind.exactKind() && b.p.Agg != Count

	if b.t.bi >= 0 {
		s.Key = b.t.bDict.labels[id%b.nb]
	}

	if b.p.Agg != Count {
		s.Format = b.o.format(y)
	}

	return s
}

// eachValue calls fn with the kept series and value of each Y value of
// row i that is drawn.
func (b *builder) eachValue(i int, fn func(k int, v num)) {
	bk := b.bkOf(i)

	for j := range b.t.ycols {
		k := b.kidx[j*b.nb+bk]
		if k < 0 {
			continue
		}

		if v, ok := b.t.yv[j].at(i); ok && !b.skipValue(v, true) {
			fn(int(k), v)
		}
	}
}

func (b *builder) aggregate(ctx context.Context) error {
	if b.r.Class == Band {
		b.aggregateBands()

		return nil
	}

	return b.aggregatePoints(ctx)
}

// aggregateBands fills each kept series' value per group, then orders
// and cuts the groups.
func (b *builder) aggregateBands() {
	ng := len(b.gLabel)
	accs := make([]acc, len(b.kept)*ng)
	seen := make([]bool, ng)

	for i := range int(b.t.n) {
		if !b.rowKept(i, false) {
			continue
		}

		g := int(b.grp[i])
		seen[g] = true

		b.eachValue(i, func(k int, v num) { accs[k*ng+g].add(v, b.p.Agg) })
	}

	var order []int

	for g, ok := range seen {
		if ok {
			order = append(order, g)
		}
	}

	groups := make([]Group, ng)
	for _, g := range order {
		groups[g] = Group{Label: b.gLabel[g], Value: math.NaN()}
		if b.gValue != nil {
			groups[g].Value = b.gValue[g]
		}

		for k := range b.kept {
			if v := accs[k*ng+g].value(b.p.Agg, b.c.Series[k].kind); finite(v.f) {
				groups[g].Total += v.f
			}
		}
	}

	b.orderGroups(order, groups)
	order = b.cutGroups(order)

	b.c.Groups = make([]Group, len(order))
	for d, g := range order {
		b.c.Groups[d] = groups[g]
	}

	for k := range b.c.Series {
		s := &b.c.Series[k]
		s.Values = make([]float64, 0, len(order))

		for _, g := range order {
			s.put(accs[k*ng+g].value(b.p.Agg, s.kind))
		}
	}
}

// orderGroups sorts group indexes into display order.
func (b *builder) orderGroups(order []int, groups []Group) {
	byX := func(x, y int) int {
		if b.gValue != nil {
			return cmp.Compare(b.gValue[x], b.gValue[y])
		}

		return cmp.Compare(groups[x].Label, groups[y].Label)
	}

	switch b.p.Order {
	case XAsc:
		slices.SortFunc(order, byX)
	case XDesc:
		slices.SortFunc(order, func(x, y int) int { return byX(y, x) })
	case YAsc, YDesc:
		desc := b.p.Order == YDesc
		slices.SortFunc(order, func(x, y int) int {
			c := cmp.Compare(groups[x].Total, groups[y].Total)
			if desc {
				c = -c
			}

			if c != 0 {
				return c
			}

			return cmp.Compare(groups[x].Label, groups[y].Label)
		})
	}
}

// cutGroups keeps the groups a bar chart or heatmap draws.
func (b *builder) cutGroups(order []int) []int {
	switch b.p.Kind {
	case Bar, Stacked:
		if len(order) > MaxBars {
			b.note(NoteBars, "Showing %s of %s bars", count(MaxBars), count(int64(len(order))))
			order = order[:MaxBars]
		}
	case Heatmap:
		b.heatNote(len(order))
		order = order[:min(len(order), MaxHeatCols)]
	case Line:
	}

	return order
}

func (b *builder) heatNote(cols int) {
	rows := len(b.kept) + b.extra

	switch {
	case cols > MaxHeatCols && rows > MaxHeatRows:
		b.note(NoteHeat, "Showing %s of %s columns and %s of %s rows",
			count(MaxHeatCols), count(int64(cols)), count(MaxHeatRows), count(int64(rows)))
	case cols > MaxHeatCols:
		b.note(NoteHeat, "Showing %s of %s columns", count(MaxHeatCols), count(int64(cols)))
	case rows > MaxHeatRows:
		b.note(NoteHeat, "Showing %s of %s rows", count(MaxHeatRows), count(int64(rows)))
	}
}

// aggregatePoints walks the rows in X order and emits one point per kept
// series at each distinct X it has values at.
func (b *builder) aggregatePoints(ctx context.Context) error {
	t := b.t
	idx := make([]int32, 0, t.n)

	for i := range int(t.n) {
		if b.rowKept(i, false) {
			idx = append(idx, int32(i))
		}
	}

	slices.SortFunc(idx, func(x, y int32) int { return cmp.Compare(t.xs[x], t.xs[y]) })

	if err := ctx.Err(); err != nil {
		return err
	}

	accs := make([]acc, len(b.kept))

	for lo := 0; lo < len(idx); {
		x := t.xs[idx[lo]]

		hi := lo
		for ; hi < len(idx) && t.xs[idx[hi]] == x; hi++ {
			b.eachValue(int(idx[hi]), func(k int, v num) { accs[k].add(v, b.p.Agg) })
		}

		for k := range accs {
			if accs[k].n > 0 {
				b.c.Series[k].putPoint(x, accs[k].value(b.p.Agg, b.c.Series[k].kind))
				accs[k] = acc{}
			}
		}

		lo = hi
	}

	return nil
}

func (b *builder) note(k NoteKind, format string, args ...any) {
	b.c.Notes = append(b.c.Notes, Note{k, fmt.Sprintf(format, args...)})
}

// rowsText is "1 row" or "12,345 rows".
func rowsText(n int64) string {
	if n == 1 {
		return "1 row"
	}

	return count(n) + " rows"
}

// count is n with thousands separators.
func count(n int64) string {
	s, err := numfmt.Number().Format(numfmt.Int(n))
	if err != nil {
		return strconv.FormatInt(n, 10)
	}

	return s
}

// finish sets the domains and the notes.
func (b *builder) finish() *Chart {
	c := b.c

	if c.X.Class == Band {
		c.XDomain = chart.Domain{Min: -0.5, Max: float64(len(c.Groups)) - 0.5}
	} else {
		c.XDomain = pointsXDomain(c.Series)
	}

	c.YDomain, c.HasY = b.yDomain()

	build := c.Notes
	c.Notes = append(slices.Clone(b.r.Notes), b.rowNotes()...)
	c.Notes = append(c.Notes, build...)

	if b.logSkipped > 0 {
		b.note(NoteLogSkipped, "Log scale skips %s zero or negative values", count(b.logSkipped))
	}

	return c
}

func pointsXDomain(ss []Series) chart.Domain {
	d := chart.Domain{Min: math.Inf(1), Max: math.Inf(-1)}

	for _, s := range ss {
		if len(s.Points) > 0 {
			d.Min, d.Max = min(d.Min, s.Points[0].X), max(d.Max, s.Points[len(s.Points)-1].X)
		}
	}

	if d.Min > d.Max {
		return chart.Domain{}
	}

	return d
}

// extent is the range of the finite values added to it.
type extent struct {
	lo, hi float64
	ok     bool
}

func (e *extent) add(v float64) {
	switch {
	case !finite(v):
	case !e.ok:
		e.lo, e.hi, e.ok = v, v, true
	default:
		e.lo, e.hi = min(e.lo, v), max(e.hi, v)
	}
}

// addStack adds the top and bottom of group g's stack, when it has a
// value: positives stack up from 0, negatives down.
func (e *extent) addStack(ss []Series, g int) {
	up, down, has := 0.0, 0.0, false

	for _, s := range ss {
		switch v := s.Values[g]; {
		case !finite(v):
		case v > 0:
			up, has = up+v, true
		default:
			down, has = down+v, true
		}
	}

	if has {
		e.add(up)
		e.add(down)
	}
}

// yDomain is the range of the drawn values: bars include 0, stacked bars
// span their stacks.
func (b *builder) yDomain() (chart.Domain, bool) {
	c := b.c

	var e extent

	if c.Kind == Stacked {
		for g := range c.Groups {
			e.addStack(c.Series, g)
		}
	} else {
		for _, s := range c.Series {
			for _, v := range s.Values {
				e.add(v)
			}

			for _, p := range s.Points {
				e.add(p.Y)
			}
		}
	}

	if !e.ok {
		return chart.Domain{}, false
	}

	if (c.Kind == Bar || c.Kind == Stacked) && c.Scale == Linear {
		e.add(0)
	}

	return chart.Domain{Min: e.lo, Max: e.hi}, true
}

// rowNotes are the notes on rows left out or not read.
func (b *builder) rowNotes() []Note {
	var ns []Note

	add := func(k NoteKind, format string, args ...any) {
		ns = append(ns, Note{k, fmt.Sprintf(format, args...)})
	}

	t, rc := b.t, b.c.Rows
	if all := max(rc.Loaded, rc.Total); rc.Charted < all {
		text := fmt.Sprintf("Charted %s of %s rows", count(rc.Charted), total(rc.Charted, all))
		if t.memCut || t.limit < MaxRows && t.n >= t.limit {
			text += fmt.Sprintf(" (chart memory limit of %d MiB)", MaxChartBytes>>20)
		}

		add(NoteRows, "%s", text)
	}

	if !rc.Complete {
		add(NoteLoading, "rows still loading")
	}

	var noX []string

	if b.noX > 0 {
		noX = append(noX, rowsText(b.noX)+" without an X value left out")
	}

	if b.badX > 0 {
		noX = append(noX, rowsText(b.badX)+" with an infinite or not-a-number X left out")
	}

	if len(noX) > 0 {
		add(NoteNoX, "%s", strings.Join(noX, "; "))
	}

	if b.overCat > 0 {
		which := "" // a number or time X keeps the window its order shows
		if !b.t.xNum {
			which = " (the first seen)"
		}

		add(NoteCategories, "%s X values shown%s; %s with others left out", count(MaxCategories), which, rowsText(b.overCat))
	}

	ns = append(ns, b.seriesNotes()...)

	return ns
}

func (b *builder) seriesNotes() []Note {
	var parts []string

	if b.extra > 0 && b.p.Kind != Heatmap {
		parts = append(parts, fmt.Sprintf("+%s more series not shown", count(int64(b.extra))))
	}

	if b.overBk > 0 {
		parts = append(parts, fmt.Sprintf("%s breakdown values tracked (the first seen), %s with others left out", count(MaxBreakdown), rowsText(b.overBk)))
	}

	if len(parts) == 0 {
		return nil
	}

	text := parts[0]
	if len(parts) == 2 {
		text += "; " + parts[1]
	}

	return []Note{{NoteSeries, text}}
}

// total is the total row count of a NoteRows: SI ("4.2M") when that
// reads differently from the charted count in SI, else every digit.
func total(charted, all int64) string {
	si := func(n int64) string {
		s, err := numfmt.SI().Format(numfmt.Int(n))
		if err != nil {
			return count(n)
		}

		return s
	}

	if all >= 1_000_000 && si(all) != si(charted) {
		return si(all)
	}

	return count(all)
}

// formatX is an X value as the hover header and band labels show it.
func formatX(v float64, typ string, loc *time.Location, f numfmt.Spec) string {
	if !finite(v) {
		return "—"
	}

	axis, err := chart.ColumnAxis(typ)
	if err != nil {
		return "—"
	}

	us := int64(v)

	switch axis {
	case chart.TimeAxisZoned:
		return time.UnixMicro(us).In(loc).Format("2006-01-02 15:04:05.999999 MST")
	case chart.TimeAxisCivil:
		t := time.UnixMicro(us).UTC()
		if typ == results.TypeDate {
			return t.Format(time.DateOnly)
		}

		return t.Format("2006-01-02 15:04:05.999999")
	case chart.TimeOfDayAxis:
		return time.UnixMicro(us).UTC().Format("15:04:05.999999")
	case chart.NumberAxis:
	}

	s, err := f.Format(numfmt.Float(v))
	if err != nil {
		return fmt.Sprint(v)
	}

	return s
}
