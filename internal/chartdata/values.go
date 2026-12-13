package chartdata

import (
	"math"
	"math/bits"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/chart"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/results"
)

// yKind is how a Y column's values are kept and aggregated.
type yKind uint8

const (
	yFloat  yKind = iota // FLOAT64: float64 arithmetic, shown as it is
	yInt                 // INT64: exact in int64
	yDec                 // NUMERIC: exact as int64 units of 10^-9 when they fit
	yBigDec              // BIGNUMERIC: as NUMERIC, but its average keeps every digit
	yAny                 // any other type: only NULL or not (Count)
)

// decScale is the fixed scale of exact decimals: NUMERIC's 9 digits.
const (
	decScale = 9
	decUnit  = 1e9
)

func kindOf(typ string) yKind {
	switch typ {
	case results.TypeFloat64:
		return yFloat
	case results.TypeInt64:
		return yInt
	case results.TypeNumeric:
		return yDec
	case results.TypeBigNumeric:
		return yBigDec
	}

	return yAny
}

// exactKind reports whether k aggregates exactly (and so shows "≈" when
// a value could not be kept exact).
func (k yKind) exactKind() bool { return k == yInt || k.decimal() }

// decimal reports NUMERIC and BIGNUMERIC, kept in units of 10^-9.
func (k yKind) decimal() bool { return k == yDec || k == yBigDec }

// Column storage. Every table column grows in blocks of blockRows
// values allocated whole, so a column's heap is exactly its blocks (no
// append slack, no copy while it grows) and a table can reserve each
// block before it allocates it.
const (
	blockShift = 12
	blockRows  = 1 << blockShift // 4,096 rows
	blockMask  = blockRows - 1
	blockWords = blockRows / 64 // words of a bitset block
)

// blocks is a column of values in blocks of blockRows.
type blocks[T any] [][]T

// push appends row i's value; rows are pushed in order.
func (c *blocks[T]) push(i int, v T) {
	if i&blockMask == 0 {
		*c = append(*c, make([]T, 0, blockRows))
	}

	k := i >> blockShift
	(*c)[k] = append((*c)[k], v)
}

func (c *blocks[T]) at(i int) T { return (*c)[i>>blockShift][i&blockMask] }

// bitset is a column of row flags in blocks of blockRows.
type bitset [][]uint64

// push appends row i's flag; rows are pushed in order.
func (s *bitset) push(i int, on bool) {
	if i&blockMask == 0 {
		*s = append(*s, make([]uint64, blockWords))
	}

	if on {
		(*s)[i>>blockShift][(i&blockMask)>>6] |= 1 << (i & 63)
	}
}

func (s *bitset) has(i int) bool { return (*s)[i>>blockShift][(i&blockMask)>>6]&(1<<(i&63)) != 0 }

// num is one Y value: f always, i too when exact (INT64, or a decimal
// in units of 10^-9).
type num struct {
	f     float64
	i     int64
	exact bool
}

// yvals is the values of one Y column: one word per row (bits of a
// float64, an int64 or a scaled decimal) and the NULL rows; a decimal's
// flt bit marks a value kept as a float because it does not fit the
// exact form. A yAny column keeps only its NULL rows.
type yvals struct {
	kind yKind
	w    blocks[uint64]
	null bitset
	flt  bitset
	rows int
}

// blockBytes is the heap of one block of c.
func (c *yvals) blockBytes() int64 {
	n := int64(blockWords*8 + sliceHeader) // NULL flags
	if c.kind != yAny {
		n += blockRows*8 + sliceHeader
	}

	if c.kind.decimal() {
		n += blockWords*8 + sliceHeader
	}

	return n
}

func (c *yvals) push(typ string, v any) {
	i := c.rows
	c.null.push(i, v == nil)
	c.rows++

	switch c.kind {
	case yAny:
		return
	case yInt:
		n, _ := v.(int64)
		c.w.push(i, uint64(n)) //nolint:gosec // the int64's bits
	case yDec, yBigDec:
		s, _ := v.(string)
		n, ok := parseScaled(s)
		c.flt.push(i, v != nil && !ok)

		if ok {
			c.w.push(i, uint64(n)) //nolint:gosec // the int64's bits
		} else {
			c.w.push(i, math.Float64bits(chart.ColumnValue(typ, v)))
		}
	case yFloat:
		c.w.push(i, math.Float64bits(chart.ColumnValue(typ, v)))
	}
}

// at is row i's value; ok is false for NULL.
func (c *yvals) at(i int) (num, bool) {
	if c.null.has(i) {
		return num{}, false
	}

	switch c.kind {
	case yAny:
		return num{f: 1, i: 1, exact: true}, true
	case yInt:
		n := int64(c.w.at(i)) //nolint:gosec // the int64's bits

		return num{f: float64(n), i: n, exact: true}, true
	case yDec, yBigDec:
		if c.flt.has(i) {
			return num{f: math.Float64frombits(c.w.at(i))}, true
		}

		n := int64(c.w.at(i)) //nolint:gosec // the int64's bits

		return num{f: float64(n) / decUnit, i: n, exact: true}, true
	case yFloat:
	}

	return num{f: math.Float64frombits(c.w.at(i))}, true
}

// parseScaled reads a plain decimal ("-12.5", "3", ".25") as units of
// 10^-9; ok is false for an exponent, more than 9 significant fraction
// digits, a value of 2^63 units or more, or anything else.
func parseScaled(s string) (int64, bool) {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	whole, frac, _ := strings.Cut(s, ".")
	frac = strings.TrimRight(frac, "0")

	if whole == "" && frac == "" || len(frac) > decScale || !digits(whole) || !digits(frac) {
		return 0, false
	}

	var u uint64

	for k := range len(whole) {
		hi, lo := bits.Mul64(u, 10)
		d := uint64(whole[k] - '0')

		if hi != 0 || lo > math.MaxInt64-d {
			return 0, false
		}

		u = lo + d
	}

	for k := range len(frac) {
		hi, lo := bits.Mul64(u, 10)
		d := uint64(frac[k] - '0')

		if hi != 0 || lo > math.MaxInt64-d {
			return 0, false
		}

		u = lo + d
	}

	for range decScale - len(frac) {
		hi, lo := bits.Mul64(u, 10)
		if hi != 0 || lo > math.MaxInt64 {
			return 0, false
		}

		u = lo
	}

	if neg {
		return -int64(u), true
	}

	return int64(u), true
}

func digits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}

	return true
}

// acc aggregates the values of one series at one X: f in float64
// always, i exactly while every value was exact and nothing overflowed
// (approx says when not). For Min and Max, i is exact while the extreme
// itself is an exact value.
type acc struct {
	f      float64 // sum, minimum or maximum
	i      int64   // the same, exactly
	n      int64
	approx bool
	done   bool  // f, i and state hold value's result (settle)
	state  uint8 // value's state once done
}

// settle is value, worked out once: the first call keeps the result in
// a (in its padding, at no extra size), later calls return it.
func (a *acc) settle(agg Agg, k yKind) out {
	if a.done {
		return out{f: a.f, i: a.i, state: a.state}
	}

	v := a.value(agg, k)
	a.f, a.i, a.state, a.done = v.f, v.i, v.state, true

	return v
}

func (a *acc) add(v num, agg Agg) {
	a.n++

	switch agg {
	case Count:
	case Min, Max:
		a.addExtreme(v, agg == Min)
	case Sum, Avg:
		a.f += v.f

		if !v.exact {
			a.approx = true
		}

		if !a.approx {
			a.i, a.approx = addInt(a.i, v.i)
		}
	}
}

// addInt is a+b, or a and true when the sum overflows int64.
func addInt(a, b int64) (int64, bool) {
	s := a + b
	if a > 0 && b > 0 && s < 0 || a < 0 && b < 0 && s >= 0 {
		return a, true
	}

	return s, false
}

// addExtreme keeps the minimum (low) or maximum: two exact values compare
// exactly, so a value kept as a float elsewhere in the group (over 2^63
// units) no longer rounds an exact winner.
func (a *acc) addExtreme(v num, low bool) {
	if a.n == 1 {
		a.f, a.i, a.approx = v.f, v.i, !v.exact

		return
	}

	switch {
	case v.exact && !a.approx:
		if low && v.i < a.i || !low && v.i > a.i {
			a.f, a.i = v.f, v.i
		}
	case !v.exact && a.approx: // as min and max compare floats (NaN wins)
		if low {
			a.f = min(a.f, v.f)
		} else {
			a.f = max(a.f, v.f)
		}
	case low && v.f < a.f || !low && v.f > a.f:
		a.f, a.i, a.approx = v.f, v.i, !v.exact
	case v.f == a.f:
		a.approx = true // an exact and a float value tie: either may be the extreme
	}
}

// Value states of exact series.
const (
	stFloat  uint8 = iota // the float64 value, as it is
	stExact               // the exact value
	stApprox              // a float64 standing in for an exact value: "≈"
)

// out is an aggregated value: f for drawing, and for exact kinds the
// exact value or the approximate state.
type out struct {
	f     float64
	i     int64
	state uint8
}

func (a *acc) value(agg Agg, k yKind) out {
	if a.n == 0 {
		return out{f: math.NaN()}
	}

	switch agg {
	case Count:
		return out{f: float64(a.n), i: a.n, state: stExact}
	case Avg:
		return a.average(k)
	case Sum, Min, Max:
	}

	switch {
	case !k.exactKind():
		return out{f: a.f}
	case a.approx:
		return out{f: a.f, state: stApprox}
	case k.decimal():
		return out{f: float64(a.i) / decUnit, i: a.i, state: stExact}
	default:
		return out{f: float64(a.i), i: a.i, state: stExact}
	}
}

// average follows BigQuery: AVG of INT64 or FLOAT64 is a FLOAT64, AVG of
// NUMERIC is a NUMERIC rounded half away from zero, and AVG of BIGNUMERIC
// keeps its 38 fraction digits: whether a mean goes past 9 digits is
// decided exactly, and such a mean is shown rounded ("≈").
func (a *acc) average(k yKind) out {
	n := float64(a.n)

	switch {
	case k.decimal() && !a.approx:
		q, r := a.i/a.n, a.i%a.n
		if k == yBigDec && r != 0 {
			// The exact quotient and remainder decide "≈"; the float only
			// draws and labels it, so q + r/n in float64 is close enough.
			f := (float64(q) + float64(r)/float64(a.n)) / decUnit

			return out{f: f, state: stApprox}
		}

		if 2*abs(r) >= uint64(a.n) { //nolint:gosec // a.n >= 1 here; never overflows: |r| < n <= 2^62
			q += sign(a.i)
		}

		return out{f: float64(q) / decUnit, i: q, state: stExact}
	case k.decimal():
		return out{f: a.f / n, state: stApprox}
	case k == yInt && !a.approx && abs(a.i) <= 1<<53:
		return out{f: float64(a.i) / n}
	case k == yInt:
		// Past 2^53 the float64 mean is not the exact one: say so.
		f := a.f / n
		if !a.approx {
			f = float64(a.i) / n
		}

		return out{f: f, state: stApprox}
	default:
		return out{f: a.f / n}
	}
}

func abs(v int64) uint64 {
	u := uint64(v) //nolint:gosec // two's complement magnitude below
	if v < 0 {
		u = -u
	}

	return u
}

func sign(v int64) int64 {
	if v < 0 {
		return -1
	}

	return 1
}

// formatValue is an aggregated value as hover shows it: exact digits
// when exact, "≈" and 15 significant digits when a float stands in for
// an exact value, else the float64 as it is.
func formatValue(f numfmt.Spec, v out, k yKind) string {
	if math.IsNaN(v.f) && v.state != stExact {
		return "—"
	}

	var (
		s   string
		err error
	)

	switch {
	case v.state == stExact && k.decimal():
		var d numfmt.Value
		if d, err = numfmt.Decimal(scaledText(v.i)); err == nil {
			s, err = f.Format(d)
		}
	case v.state == stExact:
		s, err = f.Format(numfmt.Int(v.i))
	case v.state == stApprox:
		s, err = roundedText(f, v.f)
		s = "≈" + s
	default:
		s, err = f.Format(numfmt.Float(v.f))
	}

	if err != nil {
		return strconv.FormatFloat(v.f, 'g', -1, 64)
	}

	return s
}

// roundedText is v at the 15 significant digits a float64 carries.
func roundedText(f numfmt.Spec, v float64) (string, error) {
	d, err := numfmt.Decimal(strconv.FormatFloat(v, 'g', 15, 64))
	if err != nil {
		return "", err
	}

	return f.Format(d)
}

// scaledText is units of 10^-9 as a decimal string.
func scaledText(units int64) string {
	neg := units < 0

	u := uint64(units) //nolint:gosec // two's complement magnitude below
	if neg {
		u = -u
	}

	s := strconv.FormatUint(u/decUnit, 10) + "." + leftPad(strconv.FormatUint(u%decUnit, 10), decScale)
	if neg {
		s = "-" + s
	}

	return s
}

func leftPad(s string, n int) string { return strings.Repeat("0", max(n-len(s), 0)) + s }
