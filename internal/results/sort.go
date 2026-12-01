package results

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"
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
	KeyBytes int64 // bytes of string, BYTES and decimal keys copied out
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

// GridLine maps a view line to the grid line it shows; O(log rows).
func (v *View) GridLine(line int64) int64 {
	k := sort.Search(len(v.perm), func(i int) bool { return v.starts[i+1] > line })
	if k >= len(v.perm) {
		return line
	}

	return v.first[k] + (line - v.starts[k])
}

// GridRow is the grid row at view row k.
func (v *View) GridRow(k int) int64 { return int64(v.perm[k]) }

// sortKey is one row's key; null sorts before every value.
type sortKey struct {
	null bool
	i    int64
	f    float64
	s    string
	b    []byte
	t    time.Time
	r    *big.Rat
}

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

	keys := make([]sortKey, 0, rows)

	var (
		keyBytes int64
		keyErr   error
	)

	_, err := g.ScanRows(ctx, 0, rows, func(row []any) bool {
		v, _ := LeafValue(row, c)

		k, n, err := makeKey(c.Type, v)
		if err != nil {
			keyErr = err

			return false
		}

		if keyBytes += n; keyBytes > lim.KeyBytes {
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

	compare := keyCompare(c.Type)
	slices.SortStableFunc(perm, func(a, b int32) int {
		if desc {
			return compare(keys[b], keys[a])
		}

		return compare(keys[a], keys[b])
	})

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return newView(g, perm)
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

// makeKey converts a value to its key and the bytes it copies.
func makeKey(typ string, v any) (sortKey, int64, error) {
	if v == nil {
		return sortKey{null: true}, 0, nil
	}

	switch typ {
	case TypeInt64:
		i, ok := v.(int64)

		return sortKey{i: i}, 0, typeErr(ok, typ, v)
	case TypeFloat64:
		f, ok := v.(float64)

		return sortKey{f: f}, 0, typeErr(ok, typ, v)
	case TypeBool:
		b, ok := v.(bool)
		if b {
			return sortKey{i: 1}, 0, typeErr(ok, typ, v)
		}

		return sortKey{}, 0, typeErr(ok, typ, v)
	case TypeTimestamp:
		t, ok := v.(time.Time)

		return sortKey{t: t}, 0, typeErr(ok, typ, v)
	case TypeBytes:
		b, ok := v.([]byte)

		return sortKey{b: b}, int64(len(b)), typeErr(ok, typ, v)
	case TypeNumeric, TypeBigNumeric:
		s, ok := v.(string)
		if !ok {
			return sortKey{}, 0, typeErr(false, typ, v)
		}

		r, ok := new(big.Rat).SetString(s)
		if !ok || len(s) > 100 {
			return sortKey{}, 0, fmt.Errorf("%w: %s value %q", ErrNotOrderable, typ, s)
		}

		return sortKey{r: r}, int64(len(s)), nil
	default: // STRING, DATE, DATETIME, TIME: canonical text sorts in order
		s, ok := v.(string)

		return sortKey{s: s}, int64(len(s)), typeErr(ok, typ, v)
	}
}

func typeErr(ok bool, typ string, v any) error {
	if ok {
		return nil
	}

	return fmt.Errorf("%w: %T in a %s column", ErrNotOrderable, v, typ)
}

// keyCompare orders keys ascending, NULL first.
func keyCompare(typ string) func(a, b sortKey) int {
	var values func(a, b sortKey) int

	switch typ {
	case TypeInt64, TypeBool:
		values = func(a, b sortKey) int { return cmp.Compare(a.i, b.i) }
	case TypeFloat64:
		values = func(a, b sortKey) int {
			an, bn := math.IsNaN(a.f), math.IsNaN(b.f)

			switch {
			case an && bn:
				return 0
			case an:
				return -1
			case bn:
				return 1
			}

			return cmp.Compare(a.f, b.f)
		}
	case TypeTimestamp:
		values = func(a, b sortKey) int { return a.t.Compare(b.t) }
	case TypeBytes:
		values = func(a, b sortKey) int { return bytes.Compare(a.b, b.b) }
	case TypeNumeric, TypeBigNumeric:
		values = func(a, b sortKey) int { return a.r.Cmp(b.r) }
	default:
		values = func(a, b sortKey) int { return strings.Compare(a.s, b.s) }
	}

	return func(a, b sortKey) int {
		switch {
		case a.null && b.null:
			return 0
		case a.null:
			return -1
		case b.null:
			return 1
		}

		return values(a, b)
	}
}
