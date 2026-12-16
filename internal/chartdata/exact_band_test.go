package chartdata

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExactBandGrouping(t *testing.T) {
	const a, b = int64(1) << 53, int64(1)<<53 + 1

	ts1 := time.Date(2500, 1, 1, 0, 0, 0, 0, time.UTC)
	ts2 := ts1.Add(time.Microsecond)
	loc := time.FixedZone("UTC+2", 2*3600)

	for _, tc := range []struct {
		typ    string
		v1, v2 any
	}{
		{"INT64", a, b},
		{"NUMERIC", "9007199254740992", "9007199254740993"},
		{"BIGNUMERIC", "0.100000000000000001", "0.100000000000000002"},
		{"DATETIME", "2500-01-01T00:00:00.000000", "2500-01-01T00:00:00.000001"},
		{"TIMESTAMP", ts1, ts2},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			g := memGrid(fields("x:"+tc.typ, "y:INT64"), [][]any{{tc.v1, int64(3)}, {tc.v2, int64(5)}})
			defer g.Release()

			r := resolved(t, Picks{Kind: Bar, X: "x", Y: []string{"y"}}, g)
			tb := NewTable(g, r)
			defer tb.Release()

			extend(t, tb)

			c, err := Build(t.Context(), tb, r, Options{Loaded: 2, Complete: true, Loc: loc})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Release()

			if len(c.Groups) != 2 || c.Groups[0].Label == c.Groups[1].Label || values(c, 0)[0] != 3 || values(c, 0)[1] != 5 {
				t.Errorf("distinct=%v,%v labels=%q sums=%v notes=%v", tc.v1, tc.v2, labels(c), values(c, 0), c.Notes)
			}
		})
	}
}

func TestDecimalCompareXStrictWeakOrderingAndScientificNotation(t *testing.T) {
	t.Run("SignedAndScientificEquivalence", func(t *testing.T) {
		for _, rows := range [][][]any{
			{{"2", int64(10)}, {"+2", int64(20)}, {"+2E0", int64(30)}, {"3", int64(40)}},
			{{"+2E0", int64(30)}, {"3", int64(40)}, {"2", int64(10)}, {"+2", int64(20)}},
		} {
			g := memGrid(fields("x:NUMERIC", "y:INT64"), rows)
			c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"y"}, Agg: Sum})

			var sum float64
			for _, v := range values(c, 0) {
				sum += v
			}

			var bogusCatNote string
			for _, n := range c.Notes {
				if n.Kind == NoteCategories {
					bogusCatNote = n.Text
				}
			}

			if sum != 100 || bogusCatNote != "" || len(c.Groups) != 2 ||
				c.Groups[0].Label != "2" || values(c, 0)[0] != 60 ||
				c.Groups[1].Label != "3" || values(c, 0)[1] != 40 {
				t.Errorf("got groups=%q values=%v sum=%v bogusNote=%q",
					labels(c), values(c, 0), sum, bogusCatNote)
			}

			c.Release()
			g.Release()
		}
	})

	t.Run("EquivalentScientificMergesIntoOneGroup", func(t *testing.T) {
		g := memGrid(fields("x:NUMERIC", "y:INT64"), [][]any{
			{"100", int64(3)},
			{"1e2", int64(5)},
			{"1E+2", int64(7)},
			{"0.1e3", int64(11)},
		})
		defer g.Release()

		c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"y"}, Agg: Sum})
		defer c.Release()

		if len(c.Groups) != 1 || c.Groups[0].Label != "100" || values(c, 0)[0] != 26 {
			t.Errorf("equivalent NUMERIC values split into groups=%q values=%v",
				labels(c), values(c, 0))
		}
	})

	t.Run("SignedAndScientificZerosMerge", func(t *testing.T) {
		g := memGrid(fields("x:BIGNUMERIC", "y:INT64"), [][]any{
			{"0", int64(1)},
			{"-0", int64(2)},
			{"0.00", int64(4)},
			{"-0e5", int64(8)},
		})
		defer g.Release()

		c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"y"}, Agg: Sum})
		defer c.Release()

		if len(c.Groups) != 1 || c.Groups[0].Label != "0" || values(c, 0)[0] != 15 {
			t.Errorf("zero representations split into groups=%q values=%v",
				labels(c), values(c, 0))
		}
	})

	t.Run("NegativeScientificOrderingAscAndDesc", func(t *testing.T) {
		// -9.007199254740993e15 < -9.007199254740992e15 mathematically, and both share one float64.
		smaller := "-9.007199254740993e15"
		larger := "-9.007199254740992e15"
		g := memGrid(fields("x:BIGNUMERIC", "y:INT64"), [][]any{
			{larger, int64(3)},
			{smaller, int64(5)},
		})
		defer g.Release()

		asc := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"y"}, Order: XAsc})
		defer asc.Release()

		if len(asc.Groups) != 2 || !strings.HasSuffix(asc.Groups[0].Label, "993") ||
			values(asc, 0)[0] != 5 || values(asc, 0)[1] != 3 {
			t.Errorf("XAsc ordered negative BIGNUMERIC scientific values wrong: labels=%q values=%v",
				labels(asc), values(asc, 0))
		}

		desc := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"y"}, Order: XDesc})
		defer desc.Release()

		if len(desc.Groups) != 2 || !strings.HasSuffix(desc.Groups[0].Label, "992") ||
			values(desc, 0)[0] != 3 || values(desc, 0)[1] != 5 {
			t.Errorf("XDesc ordered negative BIGNUMERIC scientific values wrong: labels=%q values=%v",
				labels(desc), values(desc, 0))
		}
	})

	t.Run("UnderscoredFloatStrictWeakOrderingAllPermutations", func(t *testing.T) {
		// strconv.ParseFloat accepts "2_000" (float 2000), while decimal parsers reject it.
		// Every permutation must partition valid decimals before non-decimals without dropping rows.
		items := [][]any{
			{"2000", int64(10)},
			{"+2000", int64(20)},
			{"2e3", int64(30)},
			{"2_000", int64(40)},
		}

		var permute func(k int)
		permute = func(k int) {
			if k == len(items) {
				g := memGrid(fields("x:NUMERIC", "y:INT64"), slices.Clone(items))
				c := build(t, g, Picks{Kind: Bar, X: "x", Y: []string{"y"}, Agg: Sum, Order: XAsc})

				if len(c.Groups) != 2 || c.Groups[0].Label != "2,000" || c.Groups[1].Label != "2_000" ||
					values(c, 0)[0] != 60 || values(c, 0)[1] != 40 {
					t.Fatalf("perm=%v got labels=%q values=%v notes=%v",
						items, labels(c), values(c, 0), c.Notes)
				}

				for _, n := range c.Notes {
					if n.Kind == NoteCategories {
						t.Fatalf("perm=%v unexpected NoteCategories: %q", items, n.Text)
					}
				}

				c.Release()
				g.Release()

				return
			}

			for i := k; i < len(items); i++ {
				items[k], items[i] = items[i], items[k]
				permute(k + 1)
				items[k], items[i] = items[i], items[k]
			}
		}

		permute(0)
	})
}

func TestExactPercentOverflow(t *testing.T) {
	for _, tc := range []struct {
		name         string
		a, b         float64
		wantHi0, hi1 float64
	}{
		{"control_mixed", math.MaxFloat64 / 2, -math.MaxFloat64 / 2, 0.5, 0},
		{"overflow_mixed", math.MaxFloat64, -math.MaxFloat64, 0.5, 0},
		{"control_same_sign", math.MaxFloat64 / 2, math.MaxFloat64 / 2, 0.5, 1.0},
		{"overflow_same_sign", math.MaxFloat64, math.MaxFloat64, 0.5, 1.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := memGrid(fields("x:STRING", "a:FLOAT64", "b:FLOAT64"), [][]any{{"one", tc.a, tc.b}})
			defer g.Release()

			c := build(t, g, Picks{Kind: Stacked, X: "x", Y: []string{"a", "b"}, Scale: Percent})
			defer c.Release()

			if c.Share(0, 0) != 0.5 || c.Share(1, 0) != 0.5 || c.TotalShare(0) != 1 {
				t.Fatalf("sum abs=%v shares=%v,%v totalShare=%v",
					c.Groups[0].Abs, c.Share(0, 0), c.Share(1, 0), c.TotalShare(0))
			}

			segs, _ := c.Stack(0, nil)
			if len(segs) != 2 || segs[0].Hi != tc.wantHi0 || segs[1].Hi != tc.hi1 {
				t.Fatalf("stack segs=%+v, want Hi=(%v,%v)", segs, tc.wantHi0, tc.hi1)
			}
		})
	}
}

func TestExactDistinctLabels(t *testing.T) {
	for _, vals := range [][]any{
		{nil, "NULL", "NULL (2)"},
		{"NULL (2)", nil, "NULL", "NULL (1)"},
		{"NULL (1)", "NULL", nil, "NULL (2)", "NULL (3)"},
	} {
		rows := make([][]any, len(vals))
		for i, v := range vals {
			rows[i] = []any{"a", v, int64(i + 1)}
		}

		g := memGrid(fields("x:STRING", "b:STRING", "y:INT64"), rows)
		c := build(t, g, Picks{Kind: Bar, X: "x", Breakdown: "b", Y: []string{"y"}})
		ns := names(c)
		c.Release()
		g.Release()

		sorted := slices.Clone(ns)
		slices.Sort(sorted)

		if len(ns) != len(vals) || len(slices.Compact(sorted)) != len(vals) {
			t.Fatalf("duplicate breakdown labels for %v: %q", vals, ns)
		}
	}
}
