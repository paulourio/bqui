package plan

import (
	"slices"
	"strings"
	"testing"
)

func TestComparisons(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want [][]string // per call: name, then args
	}{
		{"WHERE greater($2, 1577836800.000000000)", [][]string{{"greater", "$2", "1577836800.000000000"}}},
		{
			"WHERE and(between($3, 1590, 1600), in($2, 'hamlet', 'macbeth'))",
			[][]string{{"between", "$3", "1590", "1600"}, {"in", "$2", "'hamlet'", "'macbeth'"}},
		},
		{"equal($1, 'greater($2, 1)')", [][]string{{"equal", "$1", "'greater($2, 1)'"}}},
		{"less($1, 5", nil},
		{"date_add($1, 7)", nil},
		{"xgreater($1, 2)", nil},
		{"$in(1)", nil},
		{"a.equal(1, 2)", nil},
		{"equal($1, -3654)", [][]string{{"equal", "$1", "-3654"}}},
		{"GREATER_EQUAL($1, 2)", [][]string{{"GREATER_EQUAL", "$1", "2"}}},
		{"equal(date($1), 20123)", [][]string{{"equal", "date($1)", "20123"}}},
		{"in($1, {1, 2}, [3, 4])", [][]string{{"in", "$1", "{1, 2}", "[3, 4]"}}},
		{
			"equal(CAST($1 AS STRUCT<a INT64, b INT64>), equal($2, 3))",
			[][]string{{"equal", "CAST($1 AS STRUCT<a INT64, b INT64>)", "equal($2, 3)"}, {"equal", "$2", "3"}},
		},
		{"equal(f(1, 2), 3) } equal($1, 4)", [][]string{{"equal", "f(1, 2)", "3"}, {"equal", "$1", "4"}}},
		{"equal()", [][]string{{"equal"}}},
	} {
		got := Comparisons(tc.in)

		var flat [][]string

		for _, c := range got {
			row := []string{c.Name}

			for _, a := range c.Args {
				if tc.in[a.Off:a.Off+len(a.Text)] != a.Text {
					t.Errorf("%q: arg %q at %d reads %q", tc.in, a.Text, a.Off, tc.in[a.Off:a.Off+len(a.Text)])
				}

				row = append(row, a.Text)
			}

			flat = append(flat, row)
		}

		if !slices.EqualFunc(flat, tc.want, slices.Equal) {
			t.Errorf("Comparisons(%q) = %q; want %q", tc.in, flat, tc.want)
		}
	}
}

func TestSplitCall(t *testing.T) {
	name, args, ok := SplitCall(" CAST($3 AS DATE) ")
	if !ok || name != "CAST" || !slices.Equal(args, []string{"$3 AS DATE"}) {
		t.Errorf("SplitCall = %q, %q, %v", name, args, ok)
	}

	for _, s := range []string{"$3", "f(1) + g(2)", "f(1"} {
		if _, _, ok := SplitCall(s); ok {
			t.Errorf("SplitCall(%q) ok", s)
		}
	}
}

func TestComparisonsBound(t *testing.T) {
	for _, n := range []int{MaxComparisons, MaxComparisons + 1} {
		s := "and(" + strings.TrimSuffix(strings.Repeat("equal($1, 2), ", n), ", ") + ")"

		if got, want := len(Comparisons(s)), min(n, MaxComparisons); got != want {
			t.Errorf("%d calls: got %d; want %d", n, got, want)
		}
	}
}
