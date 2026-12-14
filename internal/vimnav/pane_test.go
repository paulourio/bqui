package vimnav

import (
	"math"
	"testing"
)

func TestParsePaneDir(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key  string
		want PaneDir
		ok   bool
	}{
		{key: "h", want: DirLeft, ok: true},
		{key: "j", want: DirDown, ok: true},
		{key: "k", want: DirUp, ok: true},
		{key: "l", want: DirRight, ok: true},
		{key: "w", want: DirNext, ok: true},
		{key: "W", want: DirPrev, ok: true},
		{key: "p", want: DirPrev, ok: true},
		{key: "", ok: false},
		{key: "H", ok: false},
		{key: "J", ok: false},
		{key: "K", ok: false},
		{key: "L", ok: false},
		{key: "P", ok: false},
		{key: "x", ok: false},
		{key: "left", ok: false},
	}

	for _, tc := range tests {
		got, ok := ParsePaneDir(tc.key)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParsePaneDir(%q) = (%v, %v), want (%v, %v)", tc.key, got, ok, tc.want, tc.ok)
		}
	}
}

func TestNextPane(t *testing.T) {
	t.Parallel()

	// Typical 4-pane bqui layout (top-left origin, Y downward):
	// 0: sidebar   (0,   0, 200, 800)  center (100, 400)
	// 1: editor    (200, 0, 600, 450)  center (500, 225)
	// 2: bottom    (200, 450, 600, 350) center (500, 625)
	// 3: inspector (800, 0, 300, 800)  center (950, 400)
	bquiLayout := []PaneRect{
		{X: 0, Y: 0, W: 200, H: 800},
		{X: 200, Y: 0, W: 600, H: 450},
		{X: 200, Y: 450, W: 600, H: 350},
		{X: 800, Y: 0, W: 300, H: 800},
	}

	tests := []struct {
		name   string
		rects  []PaneRect
		curIdx int
		dir    PaneDir
		steps  int
		want   int
	}{
		// Empty slice always returns -1.
		{name: "empty_next", rects: nil, curIdx: 0, dir: DirNext, steps: 1, want: -1},
		{name: "empty_prev", rects: []PaneRect{}, curIdx: -1, dir: DirPrev, steps: 1, want: -1},
		{name: "empty_spatial", rects: nil, curIdx: 0, dir: DirRight, steps: 1, want: -1},

		// DirNext / DirPrev wraparound and out-of-range curIdx.
		{name: "next_wrap", rects: bquiLayout, curIdx: 3, dir: DirNext, steps: 1, want: 0},
		{name: "next_multi_step", rects: bquiLayout, curIdx: 1, dir: DirNext, steps: 2, want: 3},
		{name: "next_steps_zero_clamped", rects: bquiLayout, curIdx: 1, dir: DirNext, steps: 0, want: 2},
		{name: "next_steps_negative_clamped", rects: bquiLayout, curIdx: 1, dir: DirNext, steps: -5, want: 2},
		{name: "next_large_steps_no_overflow", rects: bquiLayout, curIdx: 1, dir: DirNext, steps: math.MaxInt, want: (1 + math.MaxInt%4) % 4},
		{name: "next_cur_negative", rects: bquiLayout, curIdx: -1, dir: DirNext, steps: 1, want: 0},
		{name: "next_cur_oob", rects: bquiLayout, curIdx: 99, dir: DirNext, steps: 1, want: 0},
		{name: "prev_wrap", rects: bquiLayout, curIdx: 0, dir: DirPrev, steps: 1, want: 3},
		{name: "prev_multi_step", rects: bquiLayout, curIdx: 1, dir: DirPrev, steps: 3, want: 2},
		{name: "prev_steps_zero_clamped", rects: bquiLayout, curIdx: 2, dir: DirPrev, steps: 0, want: 1},
		{name: "prev_large_steps_no_overflow", rects: bquiLayout, curIdx: 1, dir: DirPrev, steps: math.MaxInt, want: (1 - math.MaxInt%4 + 4) % 4},
		{name: "prev_cur_negative", rects: bquiLayout, curIdx: -1, dir: DirPrev, steps: 1, want: 3},
		{name: "prev_cur_oob", rects: bquiLayout, curIdx: 4, dir: DirPrev, steps: 1, want: 3},

		// Spatial navigation across 4-pane bqui layout.
		{name: "sidebar_right_editor", rects: bquiLayout, curIdx: 0, dir: DirRight, steps: 1, want: 1},
		{name: "sidebar_right_2_inspector", rects: bquiLayout, curIdx: 0, dir: DirRight, steps: 2, want: 3},
		{name: "sidebar_right_clamped_at_edge", rects: bquiLayout, curIdx: 0, dir: DirRight, steps: 100, want: 3},
		{name: "editor_down_bottom", rects: bquiLayout, curIdx: 1, dir: DirDown, steps: 1, want: 2},
		{name: "bottom_up_editor", rects: bquiLayout, curIdx: 2, dir: DirUp, steps: 1, want: 1},
		{name: "editor_left_sidebar", rects: bquiLayout, curIdx: 1, dir: DirLeft, steps: 1, want: 0},
		{name: "editor_right_inspector", rects: bquiLayout, curIdx: 1, dir: DirRight, steps: 1, want: 3},
		{name: "bottom_left_sidebar", rects: bquiLayout, curIdx: 2, dir: DirLeft, steps: 1, want: 0},
		{name: "bottom_right_inspector", rects: bquiLayout, curIdx: 2, dir: DirRight, steps: 1, want: 3},
		{name: "sidebar_left_stays", rects: bquiLayout, curIdx: 0, dir: DirLeft, steps: 1, want: 0},
		{name: "editor_up_stays", rects: bquiLayout, curIdx: 1, dir: DirUp, steps: 1, want: 1},
		{name: "bottom_down_stays", rects: bquiLayout, curIdx: 2, dir: DirDown, steps: 1, want: 2},
		{name: "spatial_cur_negative_defaults_zero", rects: bquiLayout, curIdx: -1, dir: DirRight, steps: 1, want: 0},
		{name: "spatial_cur_oob_defaults_zero", rects: bquiLayout, curIdx: 10, dir: DirDown, steps: 1, want: 0},
		{name: "spatial_non_positive_steps", rects: bquiLayout, curIdx: 1, dir: DirDown, steps: 0, want: 2},
		{name: "unknown_dir_stays", rects: bquiLayout, curIdx: 2, dir: PaneDir(99), steps: 1, want: 2},
		{name: "unknown_dir_oob", rects: bquiLayout, curIdx: -1, dir: PaneDir(99), steps: 1, want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := NextPane(tc.rects, tc.curIdx, tc.dir, tc.steps)
			if got != tc.want {
				t.Fatalf("NextPane(..., cur=%d, dir=%v, steps=%d) = %d, want %d",
					tc.curIdx, tc.dir, tc.steps, got, tc.want)
			}
		})
	}
}

func TestNextPaneCrossAxisWeightAndTolerance(t *testing.T) {
	t.Parallel()

	t.Run("aligned_neighbor_beats_closer_diagonal", func(t *testing.T) {
		t.Parallel()

		// Current pane at (0, 0, 100, 100), center (50, 50).
		// Candidate 1 (diagonal): (110, 200, 100, 100), center (160, 250) -> primary=110, crossGap=100, score=510.
		// Candidate 2 (aligned):  (260, 0,   100, 100), center (310, 50)  -> primary=260, crossGap=0,   score=260.
		rects := []PaneRect{
			{X: 0, Y: 0, W: 100, H: 100},
			{X: 110, Y: 200, W: 100, H: 100},
			{X: 260, Y: 0, W: 100, H: 100},
		}
		if got := NextPane(rects, 0, DirRight, 1); got != 2 {
			t.Fatalf("expected aligned pane 2 over closer diagonal 1, got %d", got)
		}
	})

	t.Run("alignment_tolerance_ignores_jitter", func(t *testing.T) {
		t.Parallel()

		// Candidate 1 center X is only 1.5pt right of pane 0 (within paneAlignTolerance=2.0).
		// Candidate 2 center X is 200pt right.
		rects := []PaneRect{
			{X: 0, Y: 0, W: 100, H: 100},
			{X: 1.5, Y: 120, W: 100, H: 100},
			{X: 200, Y: 0, W: 100, H: 100},
		}
		if got := NextPane(rects, 0, DirRight, 1); got != 2 {
			t.Fatalf("jitter candidate within tolerance should be ignored, got %d, want 2", got)
		}
	})

	t.Run("skips_zero_sized_panes", func(t *testing.T) {
		t.Parallel()

		rects := []PaneRect{
			{X: 0, Y: 0, W: 100, H: 100},
			{X: 100, Y: 0, W: 0, H: 100},   // hidden/collapsed
			{X: 100, Y: 0, W: 100, H: 0},   // hidden/collapsed
			{X: 300, Y: 0, W: 100, H: 100}, // visible
		}
		if got := NextPane(rects, 0, DirRight, 1); got != 3 {
			t.Fatalf("expected to skip zero-sized panes to 3, got %d", got)
		}
		// Moving from a zero-sized pane stays put.
		if got := NextPane(rects, 1, DirRight, 1); got != 1 {
			t.Fatalf("moving from zero-sized pane should stay at 1, got %d", got)
		}
	})
}
