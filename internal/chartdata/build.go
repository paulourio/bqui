package chartdata

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/colstyle"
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
	// numfmt.Number()): the grid column's format. Picks.Format overrides it.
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
// one builds. It holds chart memory for what it keeps (points, values,
// labels), apart from its table's: Release it when it is no longer
// shown.
type Chart struct {
	Kind    Kind
	Scale   Scale
	X       XInfo
	Groups  []Group      // Band: in display order; Continuous: nil
	XDomain chart.Domain // Continuous: data range; Band: [-0.5, len(Groups)-0.5]
	YDomain chart.Domain // drawn values; Bar/Stacked include 0; Log10 positive only; Percent in [-1, 1]
	HasY    bool         // false: no finite value to draw (message, no axes)
	Series  []Series     // legend order (total, largest first); a heatmap's rows by Picks.Rows
	// Ys are the Y columns charted, in pick order; Breakdown is the
	// breakdown column ("" without one). Titles names the axes by them.
	Ys        []string
	Breakdown string
	Notes     []Note
	Rows      RowCount

	xType   string
	loc     *time.Location
	xFormat numfmt.Spec
	agg     Agg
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
	Label     string  // ≤ MaxLabelBytes, clipped with "…"
	Value     float64 // X value for number/time groups; NaN for categories
	Total     float64 // across drawn series (Y order)
	scaledAbs float64 // sum divided by MaxFloat64 when Abs overflows
	Abs       float64 // sum of the drawn series' absolute values: Percent's 100%
}

// Series is one drawn series.
type Series struct {
	Name   string // "revenue", "BR", or "revenue · BR"
	Y      string // the Y column
	Key    string // breakdown label, "" without breakdown
	Format numfmt.Spec
	Total  float64       // sum of the absolute raw values (Count: the count): the rank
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

// size allocates a Band series' values for n groups.
func (s *Series) size(n int) {
	s.Values = make([]float64, 0, n)
	if s.exact {
		s.ex, s.st = make([]int64, 0, n), make([]uint8, 0, n)
	}
}

// sizePoints allocates a Continuous series' n points.
func (s *Series) sizePoints(n int) {
	s.Points = make([]chart.Point, 0, n)
	if s.exact {
		s.ex, s.st = make([]int64, 0, n), make([]uint8, 0, n)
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
	// MemoryCut reports a chart that charts fewer rows than it could
	// because other tables and charts held the chart budget: memory freed
	// later lets a rebuild chart more (see MemoryFreed). A chart cut only
	// by a limit of its own (MaxRows, or rows that alone fill the budget)
	// is not marked.
	MemoryCut bool
}

// Release returns the chart's memory to the chart budget. The chart
// stays readable. It is idempotent and safe from any goroutine.
func (c *Chart) Release() {
	if c.mem != nil {
		c.mem.drop()
	}
}

// errOtherColumns reports a table built for other columns than r.
var errOtherColumns = errors.New("chartdata: the table reads other columns than the picks resolve to")

// Build aggregates t into a chart for r. Proportional to t.Rows(): off
// the main thread; ctx is checked between passes. It reserves what it
// needs from the chart budget before it allocates (sort and group
// indexes, accumulators, the chart's points and values); when the
// budget cannot hold that for every row of t it charts the first rows
// it can, with the memory note. What the chart keeps stays reserved
// until Chart.Release; the rest returns when Build does.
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

	t.plan(r)
	b := newBuilder(t, r, o)
	b.mem = t.mem.b.newHold()
	b.m = b.reserve()
	b.c.Rows.Charted = b.m
	b.c.Rows.MemoryCut = t.memCut || b.m < t.n && !b.selfCut()

	for _, pass := range []func(context.Context) error{b.groups, b.rank, b.aggregate, b.orderRows} {
		if err := ctx.Err(); err != nil {
			b.mem.drop()

			return nil, err
		}

		if err := pass(ctx); err != nil {
			b.mem.drop()

			return nil, err
		}
	}

	c := b.finish()
	b.mem.resize(c.bytes())
	c.mem = b.mem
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

	m   int64 // rows charted: the first m of the table
	mem *hold // the build's reservation, the chart's once it is built

	kidx  []int16 // series id → kept series, -1
	kept  []int   // kept series ids, legend order
	extra int     // series with values not kept

	noX, badX, overCat, overBk, logSkipped int64
	negGroups                              int64 // Band groups with a negative drawn value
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
		xType: t.xcol.Type, loc: o.Loc, xFormat: o.format(t.xcol.Name), agg: r.Picks.Agg,
		Rows: RowCount{Charted: t.n, Loaded: o.Loaded, Total: o.Total, Complete: o.Complete},
	}

	for _, y := range t.ycols {
		b.c.Ys = append(b.c.Ys, y.Name)
	}

	if t.bi >= 0 {
		b.c.Breakdown = t.bcol.Name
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

	if t.bi >= 0 && t.bkAt(i) == codeOver {
		if tally {
			b.overBk++
		}

		return false
	}

	if b.grp != nil {
		return b.grp[i] >= 0
	}

	if x := t.xAt(i); !finite(x) {
		if tally {
			b.countBadX(x)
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

func (b *builder) bkOf(i int) int { return int(b.t.bkAt(i)) }

// groups assigns each row its Band group (Continuous charts skip it).
func (b *builder) groups(context.Context) error {
	if b.r.Class != Band {
		return nil
	}

	t := b.t
	b.grp = make([]int32, b.m)

	if !t.xNum {
		b.gLabel = t.xDict.labels

		for i := range b.grp {
			c := t.xgAt(i)
			b.grp[i] = c
			b.countGroupless(i, c)
		}

		return nil
	}

	b.numberGroups()

	return nil
}

func (b *builder) countGroupless(i int, c int32) {
	if b.t.bi >= 0 && b.t.bkAt(i) == codeOver {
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
// Integer/microsecond and decimal X columns group on their exact values,
// so numbers or timestamps past 2^53 that share a float64 stay apart.
func (b *builder) numberGroups() {
	t := b.t
	if t.xDecimal {
		b.decimalGroups()

		return
	}

	if t.xInt {
		groupBy(b, func(i int) int64 { return t.xk.at(i) }, func(v int64) string {
			return formatIntX(v, t.xcol.Type, b.o.Loc, b.c.xFormat)
		})

		return
	}

	groupBy(b, t.xAt, func(v float64) string { return formatX(v, t.xcol.Type, b.o.Loc, b.c.xFormat) })
}

// groupBy assigns rows to groups of distinct key(i) among rows with a
// finite X, labelled by label.
func groupBy[K int64 | float64](b *builder, key func(i int) K, label func(K) string) {
	t := b.t
	distinct := make([]K, 0, b.m)

	for i := range int(b.m) {
		if finite(t.xAt(i)) && t.bkAt(i) != codeOver {
			distinct = append(distinct, key(i))
		}
	}

	slices.Sort(distinct)
	distinct = slices.Compact(distinct)
	distinct = cutCategories(distinct, b.p.Order == XDesc)

	b.gValue = make([]float64, len(distinct))
	b.gLabel = make([]string, len(distinct))

	for g, v := range distinct {
		b.gValue[g], b.gLabel[g] = float64(v), label(v)
	}

	for i := range b.grp {
		x := t.xAt(i)
		b.grp[i] = -1

		switch {
		case t.bkAt(i) == codeOver: // counted by rowKept
		case !finite(x):
			b.countBadX(x)
		default:
			if g, ok := slices.BinarySearch(distinct, key(i)); ok {
				b.grp[i] = int32(g) //nolint:gosec // g < MaxCategories
			} else {
				b.overCat++
			}
		}
	}
}

func cutCategories[T any](distinct []T, desc bool) []T {
	if len(distinct) <= MaxCategories {
		return distinct
	}

	if desc {
		return distinct[len(distinct)-MaxCategories:]
	}

	return distinct[:MaxCategories]
}

// decimalGroups assigns NUMERIC and BIGNUMERIC X rows to groups by exact
// decimal value while retaining each distinct group's source digits.
func (b *builder) decimalGroups() {
	t := b.t
	distinct := make([]int, 0, b.m)

	for i := range int(b.m) {
		if finite(t.xAt(i)) && t.bkAt(i) != codeOver {
			distinct = append(distinct, i)
		}
	}

	slices.SortFunc(distinct, t.compareDecimalX)
	distinct = slices.CompactFunc(distinct, func(i, j int) bool { return t.compareDecimalX(i, j) == 0 })
	distinct = cutCategories(distinct, b.p.Order == XDesc)

	b.gValue = make([]float64, len(distinct))
	b.gLabel = make([]string, len(distinct))

	for g, row := range distinct {
		b.gValue[g], b.gLabel[g] = t.xAt(row), b.decimalBandLabel(t.xd.at(row))
	}

	for i := range b.grp {
		x := t.xAt(i)
		b.grp[i] = -1

		switch {
		case t.bkAt(i) == codeOver: // counted by rowKept
		case !finite(x):
			b.countBadX(x)
		default:
			if g, ok := slices.BinarySearchFunc(distinct, i, t.compareDecimalX); ok {
				b.grp[i] = int32(g) //nolint:gosec // g < MaxCategories
			} else {
				b.overCat++
			}
		}
	}
}

func (t *Table) compareDecimalX(i, j int) int {
	if c := cmp.Compare(t.xAt(i), t.xAt(j)); c != 0 {
		return c
	}

	si, sj := t.xd.at(i), t.xd.at(j)
	if si == sj {
		return 0
	}

	a, okA := results.ParseScientificDecimal(si)
	b, okB := results.ParseScientificDecimal(sj)
	if okA && okB {
		return a.Compare(b)
	}

	if okA != okB {
		if okA {
			return -1
		}

		return 1
	}

	return cmp.Compare(si, sj)
}

func (b *builder) decimalBandLabel(text string) string {
	if n, err := numfmt.Decimal(text); err == nil {
		if s, err := b.c.xFormat.Format(n); err == nil {
			return s
		}
	}

	return text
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

// tally sums the absolute drawn values of each series (Count: counts
// them) for the ranking and marks the series that have any.
func (b *builder) tally(totals []float64, has []bool) {
	t := b.t

	for i := range int(b.m) {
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
				totals[id] += math.Abs(v.f) // large negative series rank high too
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

	if spec, ok := colstyle.FormatSpec(colstyle.Format{Kind: b.p.Format, Precision: b.p.Precision}); ok {
		s.Format = spec // the user's pick covers counts too
	} else if b.p.Agg != Count {
		s.Format = b.o.format(y)
	}

	return s
}

// orderRows sorts a heatmap's rows by Picks.Rows; the other kinds keep
// the legend order. O(rows log rows), at most MaxHeatRows.
func (b *builder) orderRows(context.Context) error {
	if b.p.Kind != Heatmap || b.p.Rows == RowsTotalDesc {
		return nil
	}

	// Stable: the legend order (total, then name) breaks ties.
	slices.SortStableFunc(b.c.Series, func(x, y Series) int {
		switch b.p.Rows {
		case RowsTotalAsc:
			return cmp.Compare(x.Total, y.Total)
		case RowsNameAsc:
			return naturalCompare(x.Name, y.Name)
		case RowsNameDesc:
			return naturalCompare(y.Name, x.Name)
		case RowsTotalDesc:
		}

		return 0
	})

	return nil
}

// naturalCompare orders a and b as text, with each run of ASCII digits
// compared as a whole number: "r9" before "r10", "2024-01-02" before
// "2024-01-10". Runs of equal value compare by their length, so "07"
// sorts after "7". O(len(a) + len(b)).
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		if !isDigit(a[0]) || !isDigit(b[0]) {
			if a[0] != b[0] {
				return cmp.Compare(a[0], b[0])
			}

			a, b = a[1:], b[1:]

			continue
		}

		i, j := digitRun(a), digitRun(b)
		if c := compareDigits(a[:i], b[:j]); c != 0 {
			return c
		}

		a, b = a[i:], b[j:]
	}

	return cmp.Compare(len(a), len(b))
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// digitRun is the length of s's leading run of ASCII digits.
func digitRun(s string) int {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}

	return i
}

// compareDigits compares two runs of digits as whole numbers, then by
// length ("7" before "07").
func compareDigits(a, b string) int {
	x, y := strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if c := cmp.Compare(len(x), len(y)); c != 0 {
		return c
	}

	if c := strings.Compare(x, y); c != 0 {
		return c
	}

	return cmp.Compare(len(a), len(b))
}

// eachValue calls fn with the kept series and value of each Y value of
// row i that is drawn, counting the values a log scale skips when tally
// is set (one walk of the rows tallies, never two).
func (b *builder) eachValue(i int, tally bool, fn func(k int, v num)) {
	bk := b.bkOf(i)

	for j := range b.t.ycols {
		k := b.kidx[j*b.nb+bk]
		if k < 0 {
			continue
		}

		if v, ok := b.t.yv[j].at(i); ok && !b.skipValue(v, tally) {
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

	for i := range int(b.m) {
		if !b.rowKept(i, false) {
			continue
		}

		g := int(b.grp[i])
		seen[g] = true

		b.eachValue(i, true, func(k int, v num) { accs[k*ng+g].add(v, b.p.Agg) })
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
			v := accs[k*ng+g].settle(b.p.Agg, b.c.Series[k].kind)
			if finite(v.f) {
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
		s.size(len(order))

		for _, g := range order {
			s.put(accs[k*ng+g].settle(b.p.Agg, s.kind))
		}
	}
}

// orderGroups sorts group indexes into display order.
func (b *builder) orderGroups(order []int, groups []Group) {
	byX := func(x, y int) int {
		if b.gValue != nil { // built in exact ascending order (INT64 too)
			return cmp.Compare(x, y)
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
// series at each distinct X it has values at. A first walk counts the
// points, so each series' points are allocated at their exact size.
func (b *builder) aggregatePoints(ctx context.Context) error {
	t := b.t
	idx := make([]int32, 0, b.m)

	for i := range int(b.m) {
		if b.rowKept(i, false) {
			idx = append(idx, int32(i))
		}
	}

	slices.SortFunc(idx, func(x, y int32) int { return cmp.Compare(t.xAt(int(x)), t.xAt(int(y))) })

	if err := ctx.Err(); err != nil {
		return err
	}

	accs := make([]acc, len(b.kept))
	counts := make([]int, len(b.kept))

	b.eachRun(idx, false, func(k int, _ num) { accs[k].n = 1 }, func(float64) {
		for k := range accs {
			if accs[k].n > 0 {
				counts[k]++
				accs[k] = acc{}
			}
		}
	})

	for k := range b.c.Series {
		b.c.Series[k].sizePoints(counts[k])
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	b.eachRun(idx, true, func(k int, v num) { accs[k].add(v, b.p.Agg) }, func(x float64) {
		for k := range accs {
			if accs[k].n > 0 {
				b.c.Series[k].putPoint(x, accs[k].value(b.p.Agg, b.c.Series[k].kind))
				accs[k] = acc{}
			}
		}
	})

	return nil
}

// eachRun walks idx (sorted by X) a run of equal X at a time: value for
// each drawn value of the run's rows, then end with the run's X.
func (b *builder) eachRun(idx []int32, tally bool, value func(k int, v num), end func(x float64)) {
	for lo := 0; lo < len(idx); {
		x := b.t.xAt(int(idx[lo]))

		hi := lo
		for ; hi < len(idx) && b.t.xAt(int(idx[hi])) == x; hi++ {
			b.eachValue(int(idx[hi]), tally, value)
		}

		end(x)

		lo = hi
	}
}

func (b *builder) note(k NoteKind, format string, args ...any) {
	b.c.Notes = append(b.c.Notes, Note{k, fmt.Sprintf(format, args...)})
}

// rowsText is "1 row" or "12,345 rows".
func rowsText(n int64) string { return plural(n, "row") }

// plural is "1 <what>" or "12,345 <what>s".
func plural(n int64, what string) string {
	if n == 1 {
		return "1 " + what
	}

	return count(n) + " " + what + "s"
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

		b.groupSizes()
	} else {
		c.XDomain = pointsXDomain(c.Series)
	}

	c.YDomain, c.HasY = b.yDomain()

	build := c.Notes
	c.Notes = append(slices.Clone(b.r.Notes), b.rowNotes()...)
	c.Notes = append(c.Notes, build...)

	if b.logSkipped > 0 {
		b.note(NoteLogSkipped, "Log scale skips %s", plural(b.logSkipped, "zero or negative value"))
	}

	if b.negGroups > 0 && c.Scale == Percent {
		b.note(NotePercentNegative, "Shares use the size of negative values in %s", plural(b.negGroups, "group"))
	}

	return c
}

// groupSizes sets each Band group's Abs and counts the groups with a
// negative drawn value. O(groups · series).
func (b *builder) groupSizes() {
	for g := range b.c.Groups {
		abs, neg := 0.0, false

		for _, s := range b.c.Series {
			if g < len(s.Values) && finite(s.Values[g]) {
				abs += math.Abs(s.Values[g])
				neg = neg || s.Values[g] < 0
			}
		}

		b.c.Groups[g].Abs = abs
		if math.IsInf(abs, 1) {
			for _, s := range b.c.Series {
				if g < len(s.Values) && finite(s.Values[g]) {
					b.c.Groups[g].scaledAbs += math.Abs(s.Values[g]) / math.MaxFloat64
				}
			}
		}
		if neg {
			b.negGroups++
		}
	}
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

// yDomain is the range of the drawn values (BarValue): bars include 0,
// stacked bars span their stacks, and shares stay within [-1, 1] when
// rounding would take a full stack past 100%.
func (b *builder) yDomain() (chart.Domain, bool) {
	c := b.c
	e := drawnExtent(c)

	if !e.ok {
		return chart.Domain{}, false
	}

	if (c.Kind == Bar || c.Kind == Stacked) && c.Scale != Log10 {
		e.add(0)
	}

	if c.Scale == Percent {
		e.lo, e.hi = max(e.lo, -1), min(e.hi, 1)
	}

	return chart.Domain{Min: e.lo, Max: e.hi}, true
}

// drawnExtent is the range of c's drawn values: stacked bars' segment
// ends, Band values as BarValue draws them, Continuous points.
func drawnExtent(c *Chart) extent {
	var e extent

	switch {
	case c.Kind == Stacked:
		var segs []Segment

		for g := range c.Groups {
			segs, _ = c.Stack(g, segs)
			for _, sg := range segs {
				e.add(sg.Lo)
				e.add(sg.Hi)
			}
		}
	case c.X.Class == Band:
		for k, s := range c.Series {
			for g := range s.Values {
				e.add(c.BarValue(k, g))
			}
		}
	default:
		for _, s := range c.Series {
			for _, p := range s.Points {
				e.add(p.Y)
			}
		}
	}

	return e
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
		if t.memCut || t.selfCut || b.m < t.n || t.limit < MaxRows && t.n >= t.limit {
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

func formatTimeX(us int64, typ string, loc *time.Location) (string, bool) {
	switch typ {
	case results.TypeTimestamp:
		return time.UnixMicro(us).In(loc).Format("2006-01-02 15:04:05.999999 MST"), true
	case results.TypeDatetime:
		return time.UnixMicro(us).UTC().Format("2006-01-02 15:04:05.999999"), true
	case results.TypeDate:
		return time.UnixMicro(us).UTC().Format(time.DateOnly), true
	case results.TypeTime:
		return time.UnixMicro(us).UTC().Format("15:04:05.999999"), true
	}

	return "", false
}

func formatIntX(v int64, typ string, loc *time.Location, f numfmt.Spec) string {
	if s, ok := formatTimeX(v, typ, loc); ok {
		return s
	}

	s, err := f.Format(numfmt.Int(v))
	if err != nil {
		return strconv.FormatInt(v, 10)
	}

	return s
}

// formatX is an X value as the hover header and band labels show it.
func formatX(v float64, typ string, loc *time.Location, f numfmt.Spec) string {
	if !finite(v) {
		return "—"
	}

	if _, err := chart.ColumnAxis(typ); err != nil {
		return "—"
	}

	if s, ok := formatTimeX(int64(v), typ, loc); ok {
		return s
	}

	if typ == results.TypeInt64 && math.Abs(v) >= 1<<53 {
		// A line places INT64 X on a float axis: from 2^53 on the value
		// shown is not the exact one.
		if s, rerr := roundedText(f, v); rerr == nil {
			return "≈" + s
		}
	}

	s, err := f.Format(numfmt.Float(v))
	if err != nil {
		return fmt.Sprint(v)
	}

	return s
}

// Estimates of what a build allocates, in bytes (64-bit).
const (
	buildSlack  = 64 << 10 // notes, names, small slices
	seriesBytes = 256      // a Series and its small fields
	groupBytes  = 128      // a group while building: Group, label, order, seen
	accBytes    = 32       // one acc
	rankBytes   = 11       // per tracked series: total, has, kept index
)

// reserve takes what charting the first rows of the table needs, for as
// many rows as the budget allows (all of them when it can), and returns
// that count. When even no rows cannot be reserved, it returns 0 and the
// build stays within its slack.
//
// The room the table reserved for its rows is taken first, so a table
// whose room was reserved charts every row it holds even when other
// charts hold the rest of the budget.
func (b *builder) reserve() int64 {
	t, n := b.t, b.t.n

	for range 4 {
		need := b.need(n)
		own := min(t.roomHeld+t.spare, need)

		if b.mem.reserve(need - own) {
			t.mem.move(b.mem, own)
			fromRoom := min(t.roomHeld, own)
			t.roomHeld -= fromRoom
			t.spare -= own - fromRoom

			return n
		}

		free := b.mem.b.available() + t.roomHeld + t.spare
		n = int64(sort.Search(int(n), func(k int) bool { return b.need(int64(k)+1) > free }))
	}

	return 0
}

// selfCut reports whether the table and a build of all its rows would
// not fit even in an empty budget: a cut by the chart's own size.
func (b *builder) selfCut() bool {
	t := b.t

	return t.mem.reserved()-t.roomHeld-t.spare+b.need(t.n) > t.mem.b.max
}

// need bounds what a build of the first m rows allocates: transients and
// the chart it keeps. It grows with m.
func (b *builder) need(m int64) int64 {
	return b.t.need(m, b.t.groupsFor(m), b.p.Kind, b.r.Class, b.p.Agg)
}

// groupsFor is how many band groups the first m rows can make: the
// category dictionary, or at most MaxCategories distinct numbers.
func (t *Table) groupsFor(m int64) int64 {
	if t.xNum {
		return min(m, MaxCategories)
	}

	return int64(len(t.xDict.labels))
}

// need bounds what charting the first m rows of t as kind (class) with
// agg allocates, with ng band groups: rank accumulators per tracked
// series, then a sort index and a point per row and drawn series a row
// feeds for a line over a number or time X, or a group index (and an
// 8-byte copy for a number X), accumulators per group and series and the
// shown values for a band chart.
func (t *Table) need(m, ng int64, kind Kind, class XClass, agg Agg) int64 {
	nb := int64(1)
	if t.bi >= 0 {
		nb = max(int64(len(t.bDict.labels)), 1)
	}

	ids := int64(len(t.yv)) * nb

	limit := int64(MaxSeries)
	if kind == Heatmap {
		limit = MaxHeatRows
	}

	kept := min(limit, ids)
	ex := int64(0)

	for j := range t.yv {
		if t.yv[j].kind.exactKind() && agg != Count {
			ex = 9
		}
	}

	need := buildSlack + ids*rankBytes + kept*seriesBytes

	if class == Continuous {
		return need + m*(4+int64(min(len(t.yv), MaxSeries))*(16+ex))
	}

	perRow := int64(4)
	if t.xNum {
		perRow += 8
	}

	shown := ng

	switch kind {
	case Bar, Stacked:
		shown = min(ng, MaxBars)
	case Heatmap:
		shown = min(ng, MaxHeatCols)
	case Line:
	}

	return need + m*perRow + ng*(kept*accBytes+groupBytes) + shown*kept*(8+ex)
}

// room is what Extend reserves beside the table's rows for charting its
// first m rows with the picks it was made for or last built (see plan).
func (t *Table) room(m int64) int64 {
	return t.roomFor(m, t.groupsFor(m))
}

func (t *Table) roomFor(m, ng int64) int64 {
	return t.need(m, ng, t.kind, t.class, t.agg)
}

// bytes is the heap the chart keeps, from its slices' capacities.
func (c *Chart) bytes() int64 {
	n := int64(buildSlack) + int64(len(c.Breakdown))

	for _, y := range c.Ys {
		n += 16 + int64(len(y))
	}

	for _, g := range c.Groups {
		n += 48 + int64(len(g.Label))
	}

	for i := range c.Series {
		s := &c.Series[i]
		n += seriesBytes + int64(len(s.Name)+len(s.Key)) +
			8*int64(cap(s.Values)) + 16*int64(cap(s.Points)) + 8*int64(cap(s.ex)) + int64(cap(s.st))
	}

	return n
}
