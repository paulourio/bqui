package chart

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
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

func TestLabelLengthBound(t *testing.T) {
	t.Parallel()

	at := strings.Repeat("é", MaxLabelRunes)
	if ClipLabel(at) != at {
		t.Error("a label of MaxLabelRunes runes was cut")
	}

	over := at + "x"
	if got := ClipLabel(over); got != at+"…" {
		t.Errorf("a label over MaxLabelRunes: %d runes", utf8.RuneCountInString(got))
	}

	var longest int

	sp := Space{ExtentPx: 500, LabelPx: func(s string) float64 { longest = max(longest, len(s)); return 10 }}
	huge := strings.Repeat("a", 8<<20)

	if k := LabelStride(func(int) string { return huge }, 1000, sp); k < 1 || longest > 4*(MaxLabelRunes+1) {
		t.Errorf("8 MiB labels: stride %d, measured %d bytes", k, longest)
	}

	if w := (Space{}).labelSize(huge); w != defaultRunePx*(MaxLabelRunes+1) {
		t.Errorf("default measure of an 8 MiB label: %v", w)
	}

	if w := (Space{}).labelSize(at); w != defaultRunePx*MaxLabelRunes {
		t.Errorf("default measure at the bound: %v", w)
	}
}
