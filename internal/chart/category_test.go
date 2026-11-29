package chart

import (
	"strconv"
	"testing"
)

func TestLabelStride(t *testing.T) {
	t.Parallel()

	short := strconv.Itoa
	if k := LabelStride(short, 10, Space{ExtentPx: 600}); k != 1 {
		t.Errorf("10 short labels on 600 pt: stride %d, want 1", k)
	}

	fifty := Space{ExtentPx: 500, LabelPx: func(string) float64 { return 50 }}
	if k := LabelStride(short, 1000, fifty); k < 100 {
		t.Errorf("1000 labels of 50 pt on 500 pt: stride %d, want ≥ 100", k)
	}

	measured := 0
	counting := Space{ExtentPx: 500, LabelPx: func(string) float64 { measured++; return 10 }}

	if k := LabelStride(short, 1_000_000, counting); k < 1 || k > 1_000_000 || measured > maxStrideSample {
		t.Errorf("a million labels: stride %d after %d measurements", k, measured)
	}

	if k := LabelStride(short, 0, fifty); k != 1 {
		t.Errorf("no labels: stride %d", k)
	}

	if k := LabelStride(short, 7, Space{}); k != 7 {
		t.Errorf("no room: stride %d, want 7", k)
	}

	huge := Space{ExtentPx: 10, LabelPx: func(string) float64 { return 1e6 }}
	if k := LabelStride(short, 5, huge); k != 5 {
		t.Errorf("labels wider than the axis: stride %d, want 5", k)
	}
}
