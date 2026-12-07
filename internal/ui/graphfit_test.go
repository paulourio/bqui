package ui

import (
	"reflect"
	"testing"
)

// TestFitPills checks the pills a node shows when they do not all fit:
// call pills fold into "+n" one at a time, and "+n" stays even when it
// alone is too wide.
func TestFitPills(t *testing.T) {
	t.Parallel()

	width := func(s string) float64 { return float64(len(s)) * 10 } // 10 per byte
	calls := []string{"SUM", "COUNT", "ARRAY_AGG", "ROW_NUMBER"}

	cases := []struct {
		avail float64
		want  []string
	}{
		{1000, []string{"SUM", "COUNT", "ARRAY_AGG", "+1"}}, // room for all: the cap of three, control
		{150, []string{"SUM", "COUNT", "+2"}},               // 30+50+20 + 2 gaps of 5
		{60, []string{"SUM", "+3"}},
		{10, []string{"+4"}}, // nothing fits: "+4" all the same
	}
	for _, c := range cases {
		if got := fitPills(calls, width, c.avail, 5); !reflect.DeepEqual(got, c.want) {
			t.Errorf("avail %v: %q, want %q", c.avail, got, c.want)
		}
	}

	if got := fitPills(nil, width, 10, 5); len(got) != 0 {
		t.Errorf("no calls: %q", got)
	}

	if got := fitPills([]string{"SUM"}, width, 1000, 5); !reflect.DeepEqual(got, []string{"SUM"}) {
		t.Errorf("one call: %q", got)
	}

	if !morePill("+3") || morePill("SUM") {
		t.Error("morePill")
	}
}

func TestEdgeLabelEstimate(t *testing.T) {
	t.Parallel()

	if got := edgeLabel(164656, true); got != "≈164,656 records" {
		t.Errorf("estimate %q", got)
	}

	if got := edgeLabel(-1, true); got != "" {
		t.Errorf("unknown estimate %q", got)
	}
}
