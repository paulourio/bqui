package results

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func sortFields() []Field {
	return []Field{
		{Name: "i", Type: TypeInt64},
		{Name: "f", Type: TypeFloat64},
		{Name: "n", Type: TypeNumeric},
		{Name: "s", Type: TypeString},
		{Name: "b", Type: TypeBool},
		{Name: "t", Type: TypeTimestamp},
		{Name: "d", Type: TypeDate},
		{Name: "y", Type: TypeBytes},
		{Name: "tags", Type: TypeString, Repeated: true},
		{Name: "g", Type: TypeGeography},
	}
}

// sortGrid holds rows id 0..n-1 in chunks; values per column are given
// by the rows argument (one []any per row, in field order).
func sortGrid(rows [][]any, chunk int) *Grid {
	m := &MemoryStore{}
	g := NewGrid(sortFields(), m)

	for start := 0; start < len(rows); start += chunk {
		AppendRows(g, m, rows[start:min(len(rows), start+chunk)])
	}

	g.Finish(nil)

	return g
}

func sortRow(i int64, f, n, s, b, t, d, y any, tags []any) []any {
	if tags == nil {
		tags = []any{}
	}

	return []any{i, f, n, s, b, t, d, y, tags, "POINT(0 0)"}
}

// viewOrder returns column i's values in the view's row order.
func viewOrder(t *testing.T, g *Grid, v *View, col int) []any {
	t.Helper()

	var out []any

	for k := range v.perm {
		row, err := g.Row(v.GridRow(k))
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, row[col])
	}

	return out
}

func TestSortViewTypes(t *testing.T) {
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := [][]any{
		sortRow(0, 2.5, "10.10", "b", true, t0.Add(time.Hour), "2024-01-02", []byte{2}, nil),
		sortRow(1, math.NaN(), "10.9", "a", false, t0, "2023-12-31", []byte{1}, []any{"x", "y"}),
		sortRow(2, nil, nil, nil, nil, nil, nil, nil, nil),
		sortRow(3, math.Inf(-1), "-1", "B", false, t0.Add(-time.Hour), "2024-01-01", []byte{}, nil),
		sortRow(4, -0.5, "9.5", "é", true, t0, "0999-01-01", []byte{1, 0}, nil),
	}
	g := sortGrid(rows, 2)
	cols := g.Columns()

	cases := []struct {
		col  int
		asc  []any // values ascending (NULLs first)
		name string
	}{
		{0, []any{int64(0), int64(1), int64(2), int64(3), int64(4)}, "INT64"},
		{1, []any{nil, math.NaN(), math.Inf(-1), -0.5, 2.5}, "FLOAT64 NaN before -Inf"},
		{2, []any{nil, "-1", "9.5", "10.10", "10.9"}, "NUMERIC exact"},
		{3, []any{nil, "B", "a", "b", "é"}, "STRING code points"},
		{4, []any{nil, false, false, true, true}, "BOOL"},
		{6, []any{nil, "0999-01-01", "2023-12-31", "2024-01-01", "2024-01-02"}, "DATE"},
		{7, []any{nil, []byte{}, []byte{1}, []byte{1, 0}, []byte{2}}, "BYTES"},
	}

	for _, c := range cases {
		for _, desc := range []bool{false, true} {
			v, err := SortView(context.Background(), g, cols[c.col], desc, DefaultSortLimits)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}

			want := c.asc
			if desc {
				want = reverse(c.asc)
			}

			got := viewOrder(t, g, v, c.col)
			if !sameValues(got, want) {
				t.Errorf("%s desc=%v: got %v, want %v", c.name, desc, got, want)
			}
		}
	}
}

func reverse(vs []any) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[len(vs)-1-i] = v
	}

	return out
}

func sameValues(a, b []any) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		af, aok := a[i].(float64)
		bf, bok := b[i].(float64)

		if aok && bok && math.IsNaN(af) && math.IsNaN(bf) {
			continue
		}

		if !reflect.DeepEqual(a[i], b[i]) {
			return false
		}
	}

	return true
}

// TestSortViewStableAndTimestamp: equal keys keep the server's order both
// ways; TIMESTAMP orders by instant.
func TestSortViewStableAndTimestamp(t *testing.T) {
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := [][]any{
		sortRow(0, 1.0, nil, nil, nil, t0, nil, nil, nil),
		sortRow(1, 1.0, nil, nil, nil, t0.Add(-time.Minute), nil, nil, nil),
		sortRow(2, 1.0, nil, nil, nil, t0.Add(time.Minute), nil, nil, nil),
	}
	g := sortGrid(rows, 10)
	cols := g.Columns()

	for _, desc := range []bool{false, true} {
		v, err := SortView(context.Background(), g, cols[1], desc, DefaultSortLimits)
		if err != nil {
			t.Fatal(err)
		}

		if got := viewOrder(t, g, v, 0); !reflect.DeepEqual(got, []any{int64(0), int64(1), int64(2)}) {
			t.Errorf("ties desc=%v: %v", desc, got)
		}
	}

	v, _ := SortView(context.Background(), g, cols[5], false, DefaultSortLimits)
	if got := viewOrder(t, g, v, 0); !reflect.DeepEqual(got, []any{int64(1), int64(0), int64(2)}) {
		t.Errorf("TIMESTAMP: %v", got)
	}
}

// TestSortViewLines: rows of several lines map whole, in view order.
func TestSortViewLines(t *testing.T) {
	rows := [][]any{
		sortRow(0, 3.0, nil, nil, nil, nil, nil, nil, []any{"a", "b", "c"}),
		sortRow(1, 1.0, nil, nil, nil, nil, nil, nil, nil),
		sortRow(2, 2.0, nil, nil, nil, nil, nil, nil, []any{"d", "e"}),
	}
	g := sortGrid(rows, 2)

	v, err := SortView(context.Background(), g, g.Columns()[1], false, DefaultSortLimits)
	if err != nil {
		t.Fatal(err)
	}

	_, lines, _ := g.Size()
	if v.Lines() != lines {
		t.Fatalf("view has %d lines, grid %d", v.Lines(), lines)
	}

	var got []string

	for line := range v.Lines() {
		pos, _ := g.Locate(v.GridLine(line))
		got = append(got, strings.Repeat("|", pos.Sub)+string(rune('0'+pos.Row)))
	}

	if want := []string{"1", "2", "|2", "0", "|0", "||0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("lines %v, want %v", got, want)
	}
}

func TestSortViewRefusals(t *testing.T) {
	rows := [][]any{sortRow(0, 1.0, "1", "abc", nil, nil, nil, nil, nil)}
	g := sortGrid(rows, 10)
	cols := g.Columns()

	for _, i := range []int{8, 9} { // tags (array), g (GEOGRAPHY)
		if _, err := SortView(context.Background(), g, cols[i], false, DefaultSortLimits); !errors.Is(err, ErrNotOrderable) {
			t.Errorf("%s: %v", cols[i].Name, err)
		}
	}

	m := &MemoryStore{}
	loading := NewGrid(sortFields(), m)
	AppendRows(loading, m, rows)

	if _, err := SortView(context.Background(), loading, cols[0], false, DefaultSortLimits); !errors.Is(err, ErrSortIncomplete) {
		t.Errorf("loading grid: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := SortView(ctx, g, cols[0], false, DefaultSortLimits); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestSortViewLimits(t *testing.T) {
	big := strings.Repeat("x", 1000)

	var rows [][]any
	for i := range 100 {
		rows = append(rows, sortRow(int64(i), float64(-i), nil, big, nil, nil, nil, nil, nil))
	}

	g := sortGrid(rows, 30)
	cols := g.Columns()

	intBacking := int64(100) * int64(unsafe.Sizeof(intKey{}))

	if _, err := SortView(context.Background(), g, cols[0], false, SortLimits{Rows: 100, KeyBytes: intBacking}); err != nil {
		t.Errorf("100 rows at the limit: %v", err)
	}

	if _, err := SortView(context.Background(), g, cols[0], false, SortLimits{Rows: 100, KeyBytes: intBacking - 1}); !errors.Is(err, ErrSortTooLarge) {
		t.Errorf("int backing bytes over the limit: %v", err)
	}

	if _, err := SortView(context.Background(), g, cols[0], false, SortLimits{Rows: 99, KeyBytes: intBacking}); !errors.Is(err, ErrSortTooLarge) {
		t.Errorf("100 rows over 99: %v", err)
	}

	strTotal := int64(100)*int64(unsafe.Sizeof(strKey{})) + 100*1000

	if _, err := SortView(context.Background(), g, cols[3], false, SortLimits{Rows: 100, KeyBytes: strTotal}); err != nil {
		t.Errorf("keys at the limit: %v", err)
	}

	if _, err := SortView(context.Background(), g, cols[3], false, SortLimits{Rows: 100, KeyBytes: strTotal - 1}); !errors.Is(err, ErrSortTooLarge) {
		t.Errorf("keys over the limit: %v", err)
	}
}

func TestParseDecimalAndSortRejectsExponentDoS(t *testing.T) {
	// Zero-alloc parsing and exact ordering across NUMERIC and BIGNUMERIC extremes.
	ordered := []string{
		"-578960446186580977117854925043439539266.34992332820282019728792003956564819968",
		"-578960446186580977117854925043439539266.34992332820282019728792003956564819967",
		"-10.9",
		"-10.10",
		"-2",
		"-0.001",
		"-0.0009999",
		"0",
		"0.0009999",
		"0.001",
		"9.5",
		"10.10",
		"10.9",
		"578960446186580977117854925043439539266.34992332820282019728792003956564819966",
		"578960446186580977117854925043439539266.34992332820282019728792003956564819967",
	}

	for i := range len(ordered) - 1 {
		a, okA := ParseDecimal(ordered[i])
		b, okB := ParseDecimal(ordered[i+1])

		if !okA || !okB {
			t.Fatalf("ParseDecimal failed on %q or %q", ordered[i], ordered[i+1])
		}

		if got := a.Compare(b); got >= 0 {
			t.Errorf("Compare(%q, %q) = %d, want < 0", ordered[i], ordered[i+1], got)
		}

		if got := b.Compare(a); got <= 0 {
			t.Errorf("Compare(%q, %q) = %d, want > 0", ordered[i+1], ordered[i], got)
		}
	}

	// Canonical equality across leading/trailing zeros and signed zero.
	for _, pair := range [][2]string{
		{"0", "-0.000"},
		{"+0", "0.0"},
		{"10.10", "00010.1"},
		{"0.005", ".00500"},
		{"5.", "+5.00"},
	} {
		a, okA := ParseDecimal(pair[0])
		b, okB := ParseDecimal(pair[1])

		if !okA || !okB || a.Compare(b) != 0 {
			t.Errorf("pair %v: ok=(%v,%v) cmp=%d, want equal", pair, okA, okB, a.Compare(b))
		}
	}

	// Scientific-notation DoS and >100-byte strings must fail immediately.
	for _, bad := range []string{
		"",
		"-",
		"+",
		".",
		"-.",
		"1..2",
		"1e100000000",
		"1E100",
		" 1",
		strings.Repeat("9", MaxDecimalBytes+1),
	} {
		if _, ok := ParseDecimal(bad); ok {
			t.Errorf("ParseDecimal(%q) = ok, want false", bad)
		}
	}

	// Exactly MaxDecimalBytes digits is accepted (control).
	if _, ok := ParseDecimal(strings.Repeat("9", MaxDecimalBytes)); !ok {
		t.Error("ParseDecimal rejected exact MaxDecimalBytes digits")
	}

	// Zero heap allocations for ParseDecimal.
	if allocs := testing.AllocsPerRun(100, func() {
		_, _ = ParseDecimal("578960446186580977117854925043439539266.34992332820282019728792003956564819967")
	}); allocs != 0 {
		t.Errorf("ParseDecimal allocated %v times, want 0", allocs)
	}

	// SortView rejects scientific-notation DoS in NUMERIC column.
	g := sortGrid([][]any{sortRow(0, 0.0, "1e100000000", "", false, time.Time{}, "", nil, nil)}, 10)
	if _, err := SortView(context.Background(), g, g.Columns()[2], false, DefaultSortLimits); !errors.Is(err, ErrNotOrderable) {
		t.Errorf("SortView(1e100000000) = %v, want ErrNotOrderable", err)
	}
}
