package results

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unsafe"
)

// Errors of a local sort.
var (
	// ErrNotOrderable reports a column this Mac cannot order: GEOGRAPHY,
	// JSON, INTERVAL, RANGE, STRUCT or a column inside an array.
	ErrNotOrderable = errors.New("results: column cannot be sorted here")
	// ErrSortTooLarge reports a grid over SortLimits (rows or key bytes).
	ErrSortTooLarge = errors.New("results: too large to sort here")
	// ErrSortIncomplete reports a grid whose rows are not all loaded.
	ErrSortIncomplete = errors.New("results: not every row is loaded")
)

// SortLimits bound a local sort.
type SortLimits struct {
	Rows     int64 // logical rows
	KeyBytes int64 // bytes of key slices and copied string/BYTES payloads
}

// DefaultSortLimits sort up to 500,000 rows and 64 MiB of keys. On a Mac
// Mini M4 (2026-12-01) 500,000 rows sort in at most 0.44 s (100-byte
// strings, the slowest kind measured) with 48 MiB of keys; at 1,000,000
// rows such strings pass the key cap.
var DefaultSortLimits = SortLimits{Rows: 500_000, KeyBytes: 64 << 20}

// Orderable reports whether a column of type typ can be sorted here.
func Orderable(c Column) bool {
	if c.Repeated {
		return false
	}

	switch c.Type {
	case TypeInt64, TypeFloat64, TypeNumeric, TypeBigNumeric, TypeString, TypeBytes, TypeBool,
		TypeTimestamp, TypeDate, TypeDatetime, TypeTime:
		return true
	}

	return false
}

// View is a sorted order of a grid's rows: view line ↔ grid line. It is
// immutable.
type View struct {
	perm   []int32 // view row → grid row
	starts []int64 // view row → its first view line; one extra entry: the total
	first  []int64 // view row → the grid row's first grid line
}

// Lines is the number of lines of the view (the grid's).
func (v *View) Lines() int64 { return v.starts[len(v.starts)-1] }

// Row is the view row a view line belongs to (len(perm) past the end);
// O(log rows).
func (v *View) Row(line int64) int {
	return sort.Search(len(v.perm), func(i int) bool { return v.starts[i+1] > line })
}

// GridLine maps a view line to the grid line it shows; O(log rows).
func (v *View) GridLine(line int64) int64 {
	k := v.Row(line)
	if k >= len(v.perm) {
		return line
	}

	return v.first[k] + (line - v.starts[k])
}

// GridRow is the grid row at view row k.
func (v *View) GridRow(k int) int64 { return int64(v.perm[k]) }

// Pointer-free typed sort keys for numeric, boolean, timestamp and decimal
// columns so the Go GC never scans them, plus compact string/bytes keys.
type (
	intKey struct {
		v    int64
		null bool
	}
	boolKey  uint8 // 0 = null, 1 = false, 2 = true
	floatKey struct {
		v    float64
		null bool
	}
	timeKey struct {
		sec  int64
		nsec int32
		null bool
	}
	decKey struct {
		v    Decimal
		null bool
	}
	bytesKey struct {
		v    []byte
		null bool
	}
	strKey struct {
		v    string
		null bool
	}
)

// SortView orders the rows of a complete grid by column c, stable, in
// BigQuery's default NULL order: ascending puts NULLs first, descending
// last (the reverse order). FLOAT64 puts NaN before -Inf ascending, as
// BigQuery does; NUMERIC and BIGNUMERIC compare exactly. It reads every
// row once (ScanRows) and is proportional to the rows: call it off the
// main thread. It refuses a grid still loading (ErrSortIncomplete),
// over lim (ErrSortTooLarge, naming the limit) and a column it cannot
// order (ErrNotOrderable).
func SortView(ctx context.Context, g *Grid, c Column, desc bool, lim SortLimits) (*View, error) {
	if !Orderable(c) {
		return nil, fmt.Errorf("%w: %s (%s)", ErrNotOrderable, c.Name, c.Type)
	}

	rows, _, complete := g.Size()

	switch {
	case !complete:
		return nil, ErrSortIncomplete
	case rows > lim.Rows:
		return nil, fmt.Errorf("%w: %d rows exceed %d", ErrSortTooLarge, rows, lim.Rows)
	}

	perm, err := sortPerm(ctx, g, c, rows, desc, lim)
	if err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return newView(g, perm)
}

func sortPerm(ctx context.Context, g *Grid, c Column, rows int64, desc bool, lim SortLimits) ([]int32, error) {
	switch c.Type {
	case TypeInt64:
		return scanAndSort(ctx, g, c, rows, desc, lim, makeIntKey, cmpIntKey)
	case TypeBool:
		return scanAndSort(ctx, g, c, rows, desc, lim, makeBoolKey, cmpBoolKey)
	case TypeFloat64:
		return scanAndSort(ctx, g, c, rows, desc, lim, makeFloatKey, cmpFloatKey)
	case TypeTimestamp:
		return scanAndSort(ctx, g, c, rows, desc, lim, makeTimeKey, cmpTimeKey)
	case TypeNumeric, TypeBigNumeric:
		return scanAndSort(ctx, g, c, rows, desc, lim, func(v any) (decKey, int64, error) {
			return makeDecKey(c.Type, v)
		}, cmpDecKey)
	case TypeBytes:
		return scanAndSort(ctx, g, c, rows, desc, lim, makeBytesKey, cmpBytesKey)
	default: // STRING, DATE, DATETIME, TIME: canonical text sorts in order
		return scanAndSort(ctx, g, c, rows, desc, lim, func(v any) (strKey, int64, error) {
			return makeStrKey(c.Type, v)
		}, cmpStrKey)
	}
}

func scanAndSort[K any](ctx context.Context, g *Grid, c Column, rows int64, desc bool, lim SortLimits,
	extract func(any) (K, int64, error), compare func(a, b K) int,
) ([]int32, error) {
	var zero K

	elemBytes := int64(unsafe.Sizeof(zero)) //nolint:gosec // sizeof a small key struct (<= 64 bytes)
	keyBytes := rows * elemBytes

	if lim.KeyBytes > 0 && keyBytes > lim.KeyBytes {
		return nil, fmt.Errorf("%w: keys exceed %d bytes", ErrSortTooLarge, lim.KeyBytes)
	}

	keys := make([]K, 0, rows)

	var keyErr error

	_, err := g.ScanRows(ctx, 0, rows, func(row []any) bool {
		v, _ := LeafValue(row, c)

		k, n, err := extract(v)
		if err != nil {
			keyErr = err

			return false
		}

		if keyBytes += n; lim.KeyBytes > 0 && keyBytes > lim.KeyBytes {
			keyErr = fmt.Errorf("%w: keys exceed %d bytes", ErrSortTooLarge, lim.KeyBytes)

			return false
		}

		keys = append(keys, k)

		return true
	})

	switch {
	case err != nil:
		return nil, err
	case keyErr != nil:
		return nil, keyErr
	case int64(len(keys)) != rows:
		return nil, fmt.Errorf("%w: read %d of %d rows", ErrSortIncomplete, len(keys), rows)
	}

	perm := make([]int32, rows)
	for i := range perm {
		perm[i] = int32(i)
	}

	slices.SortStableFunc(perm, func(a, b int32) int {
		if desc {
			return compare(keys[b], keys[a])
		}

		return compare(keys[a], keys[b])
	})

	return perm, nil
}

func newView(g *Grid, perm []int32) (*View, error) {
	v := &View{perm: perm, starts: make([]int64, len(perm)+1), first: make([]int64, len(perm))}

	_, lines, _ := g.Size()

	firsts := make([]int64, len(perm)+1)
	for r := range perm {
		f, err := g.FirstLine(int64(r))
		if err != nil {
			return nil, err
		}

		firsts[r] = f
	}

	firsts[len(perm)] = lines

	for k, r := range perm {
		v.first[k] = firsts[r]
		v.starts[k+1] = v.starts[k] + firsts[r+1] - firsts[r]
	}

	return v, nil
}

func makeIntKey(v any) (intKey, int64, error) {
	if v == nil {
		return intKey{null: true}, 0, nil
	}

	i, ok := v.(int64)

	return intKey{v: i}, 0, typeErr(ok, TypeInt64, v)
}

func makeBoolKey(v any) (boolKey, int64, error) {
	if v == nil {
		return 0, 0, nil
	}

	b, ok := v.(bool)
	if !ok {
		return 0, 0, typeErr(false, TypeBool, v)
	}

	if b {
		return 2, 0, nil
	}

	return 1, 0, nil
}

func makeFloatKey(v any) (floatKey, int64, error) {
	if v == nil {
		return floatKey{null: true}, 0, nil
	}

	f, ok := v.(float64)

	return floatKey{v: f}, 0, typeErr(ok, TypeFloat64, v)
}

func makeTimeKey(v any) (timeKey, int64, error) {
	if v == nil {
		return timeKey{null: true}, 0, nil
	}

	t, ok := v.(time.Time)
	if !ok {
		return timeKey{}, 0, typeErr(false, TypeTimestamp, v)
	}

	return timeKey{sec: t.Unix(), nsec: int32(t.Nanosecond())}, 0, nil //nolint:gosec // Nanosecond is in [0, 999_999_999]
}

func makeDecKey(typ string, v any) (decKey, int64, error) {
	if v == nil {
		return decKey{null: true}, 0, nil
	}

	s, ok := v.(string)
	if !ok {
		return decKey{}, 0, typeErr(false, typ, v)
	}

	if len(s) > MaxDecimalBytes {
		return decKey{}, 0, fmt.Errorf("%w: %s value length %d exceeds %d", ErrNotOrderable, typ, len(s), MaxDecimalBytes)
	}

	d, ok := ParseDecimal(s)
	if !ok {
		return decKey{}, 0, fmt.Errorf("%w: %s value %q", ErrNotOrderable, typ, s)
	}

	return decKey{v: d}, 0, nil
}

func makeBytesKey(v any) (bytesKey, int64, error) {
	if v == nil {
		return bytesKey{null: true}, 0, nil
	}

	b, ok := v.([]byte)

	return bytesKey{v: b}, int64(len(b)), typeErr(ok, TypeBytes, v)
}

func makeStrKey(typ string, v any) (strKey, int64, error) {
	if v == nil {
		return strKey{null: true}, 0, nil
	}

	s, ok := v.(string)

	return strKey{v: s}, int64(len(s)), typeErr(ok, typ, v)
}

func typeErr(ok bool, typ string, v any) error {
	if ok {
		return nil
	}

	return fmt.Errorf("%w: %T in a %s column", ErrNotOrderable, v, typ)
}

func cmpNull(an, bn bool) (int, bool) {
	switch {
	case an && bn:
		return 0, true
	case an:
		return -1, true
	case bn:
		return 1, true
	default:
		return 0, false
	}
}

func cmpIntKey(a, b intKey) int {
	if c, done := cmpNull(a.null, b.null); done {
		return c
	}

	return cmp.Compare(a.v, b.v)
}

func cmpBoolKey(a, b boolKey) int {
	return cmp.Compare(a, b)
}

func cmpFloatKey(a, b floatKey) int {
	if c, done := cmpNull(a.null, b.null); done {
		return c
	}

	an, bn := math.IsNaN(a.v), math.IsNaN(b.v)

	switch {
	case an && bn:
		return 0
	case an:
		return -1
	case bn:
		return 1
	}

	return cmp.Compare(a.v, b.v)
}

func cmpTimeKey(a, b timeKey) int {
	if c, done := cmpNull(a.null, b.null); done {
		return c
	}

	if c := cmp.Compare(a.sec, b.sec); c != 0 {
		return c
	}

	return cmp.Compare(a.nsec, b.nsec)
}

func cmpDecKey(a, b decKey) int {
	if c, done := cmpNull(a.null, b.null); done {
		return c
	}

	return a.v.Compare(b.v)
}

func cmpBytesKey(a, b bytesKey) int {
	if c, done := cmpNull(a.null, b.null); done {
		return c
	}

	return bytes.Compare(a.v, b.v)
}

func cmpStrKey(a, b strKey) int {
	if c, done := cmpNull(a.null, b.null); done {
		return c
	}

	return strings.Compare(a.v, b.v)
}
