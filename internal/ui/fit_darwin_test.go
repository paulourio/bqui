//go:build darwin

package ui

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// fakeMeasure is a proportional width: every rune has its own advance, so
// strings of equal length usually differ in width.
func fakeMeasure(calls *int) func(string) float64 {
	return func(s string) float64 {
		*calls++

		var w float64
		for _, r := range s {
			w += 3 + float64(r%17)/2
		}

		return w
	}
}

// naiveFit is the reference: measure every text of every column.
func naiveFit(header []float64, texts [][]string, measure func(string) float64, pad, minW, maxW float64) []float64 {
	out := make([]float64, len(header))

	for i, h := range header {
		w := h + pad
		for _, t := range texts[i] {
			w = max(w, measure(t)+pad)
		}

		out[i] = min(max(w, minW), maxW)
	}

	return out
}

func randomTexts(rng *rand.Rand, cols, rows int) [][]string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzMW0123456789 .,日本é😀"

	runes := []rune(alphabet)
	out := make([][]string, cols)

	for c := range out {
		for range rows {
			var b strings.Builder
			for range rng.IntN(4 + c*6) {
				b.WriteRune(runes[rng.IntN(len(runes))])
			}

			out[c] = append(out[c], b.String())
		}

		// Duplicates, as real columns have.
		for range rows / 4 {
			out[c] = append(out[c], out[c][rng.IntN(len(out[c]))])
		}
	}

	return out
}

func TestFitWidthsMatchesNaive(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))

	for trial := range 200 {
		cols := 1 + rng.IntN(6)
		texts := randomTexts(rng, cols, rng.IntN(60))

		header := make([]float64, cols)
		for i := range header {
			header[i] = float64(rng.IntN(120))
		}

		maxW := 40 + float64(rng.IntN(300))

		var naiveCalls, calls int

		want := naiveFit(header, texts, fakeMeasure(&naiveCalls), colPadding, colMinWidth, maxW)

		distinct := 0

		for _, col := range texts {
			seen := map[string]bool{}

			for _, s := range col {
				if s != "" && !seen[s] {
					seen[s] = true
					distinct++
				}
			}
		}

		cp := make([][]string, len(texts))
		for i := range texts {
			cp[i] = slices.Clone(texts[i])
		}

		got := fitWidths(header, cp, fakeMeasure(&calls), colPadding, colMinWidth, maxW)
		if !slices.Equal(got, want) {
			t.Fatalf("trial %d: fitWidths = %v, want %v", trial, got, want)
		}

		if calls > distinct {
			t.Fatalf("trial %d: %d measure calls for %d distinct texts", trial, calls, distinct)
		}
	}
}

func TestFitWidthsStopsAtCap(t *testing.T) {
	long := []string{strings.Repeat("w", 200), strings.Repeat("x", 150), strings.Repeat("y", 120), "z"}
	texts := [][]string{slices.Clone(long), slices.Clone(long), slices.Clone(long)}

	var calls int

	got := fitWidths([]float64{10, 20, 30}, texts, fakeMeasure(&calls), colPadding, colMinWidth, 100)
	if calls != len(texts) {
		t.Errorf("measure calls = %d, want 1 per column (%d)", calls, len(texts))
	}

	for i, w := range got {
		if w != 100 {
			t.Errorf("column %d width = %v, want the cap 100", i, w)
		}
	}
}
