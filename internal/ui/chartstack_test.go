package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/chartdata"
)

// A stack of 10, -5, 4, -2 (in stack order) reads top to bottom as 4,
// 10, -5, -2: the positives from the top down, then the negatives from
// zero down.
func TestStackTopDown(t *testing.T) {
	segs := []chartdata.Segment{
		{Series: 0, Lo: 0, Hi: 10},
		{Series: 1, Lo: -5, Hi: 0},
		{Series: 2, Lo: 10, Hi: 14},
		{Series: 3, Lo: -7, Hi: -5},
	}

	if got := stackTopDown(segs, nil); !slices.Equal(got, []int{2, 0, 1, 3}) {
		t.Fatalf("order %v, want [2 0 1 3]", got)
	}

	// Positives only read in reverse stack order.
	if got := stackTopDown([]chartdata.Segment{segs[0], segs[2]}, nil); !slices.Equal(got, []int{1, 0}) {
		t.Fatalf("positives: %v, want [1 0]", got)
	}
}

func TestStackHit(t *testing.T) {
	segs := []chartdata.Segment{
		{Series: 0, Lo: 0, Hi: 10},
		{Series: 1, Lo: -5, Hi: 0},
		{Series: 2, Lo: 10, Hi: 14},
		{Series: 3, Lo: -7, Hi: -5},
	}

	for _, c := range []struct {
		v    float64
		want int
	}{
		{5, 0},
		{12, 2},
		{10, 2},
		{-1, 1},
		{-6, 3},
		{-5, 3},
		{14, 2},
		{15, -1},
		{-8, -1}, // above and below the stack
	} {
		if got := stackHit(segs, c.v); got != c.want {
			t.Errorf("stackHit(%v) = %d, want %d", c.v, got, c.want)
		}
	}
}
