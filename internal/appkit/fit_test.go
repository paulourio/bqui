package appkit

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

const (
	testPad = 18.0
	testMin = 48.0
)

// fakeMeasure is a proportional width: every rune has its own advance, so
// strings of equal length usually differ in width. Headers are wider.
func fakeMeasure(calls *int) func(FitCell) float64 {
	return func(c FitCell) float64 {
		*calls++

		var w float64
		for _, r := range c.Text {
			w += 3 + float64(r%17)/2
		}

		if c.Font == FontHeader {
			w *= 1.1
		}

		return w
	}
}

// naiveFit is the reference: measure every text of every column.
func naiveFit(cols []FitColumn, measure func(FitCell) float64, lim FitLimits) []float64 {
	out := make([]float64, len(cols))

	for i, c := range cols {
		w := measure(FitCell{Text: c.Header, Font: FontHeader}) + lim.Pad
		for _, t := range c.Texts {
			w = max(w, measure(t)+lim.Pad)
		}

		out[i] = min(max(w, lim.Min), lim.Max)
	}

	return out
}

func randomText(rng *rand.Rand, n int) string {
	runes := []rune("abcdefghijklmnopqrstuvwxyzMW0123456789 .,日本é😀")

	var b strings.Builder
	for range n {
		b.WriteRune(runes[rng.IntN(len(runes))])
	}

	return b.String()
}

func randomColumns(rng *rand.Rand, cols, rows int) []FitColumn {
	out := make([]FitColumn, cols)

	for c := range out {
		out[c].Header = randomText(rng, rng.IntN(20))

		for range rows {
			out[c].Texts = append(out[c].Texts, FitCell{Text: randomText(rng, rng.IntN(4+min(c, 40)*6)), Font: TextFont(rng.IntN(2))})
		}

		// Duplicates, as real columns have.
		for range rows / 4 {
			out[c].Texts = append(out[c].Texts, out[c].Texts[rng.IntN(len(out[c].Texts))])
		}
	}

	return out
}

func cloneColumns(cols []FitColumn) []FitColumn {
	out := slices.Clone(cols)
	for i := range out {
		out[i].Texts = slices.Clone(out[i].Texts)
	}

	return out
}

func TestFitWidthsMatchesNaive(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))

	for trial := range 200 {
		cols := randomColumns(rng, 1+rng.IntN(6), rng.IntN(60))
		lim := FitLimits{Pad: testPad, Min: testMin, Max: 50 + float64(rng.IntN(300))}.WithDefaults()

		var naiveCalls, calls int

		want := naiveFit(cols, fakeMeasure(&naiveCalls), lim)

		distinct := len(cols) // headers

		for _, c := range cols {
			seen := map[FitCell]bool{}

			for _, s := range c.Texts {
				if s.Text != "" && !seen[s] {
					seen[s] = true
					distinct++
				}
			}
		}

		got := FitWidths(cloneColumns(cols), fakeMeasure(&calls), nil, lim)
		if !slices.Equal(got, want) {
			t.Fatalf("trial %d: FitWidths = %v, want %v", trial, got, want)
		}

		if calls > distinct {
			t.Fatalf("trial %d: %d measure calls for %d distinct texts", trial, calls, distinct)
		}
	}
}

func TestFitWidthsStopsAtCap(t *testing.T) {
	long := []FitCell{{Text: strings.Repeat("w", 200)}, {Text: strings.Repeat("x", 150)}, {Text: strings.Repeat("y", 120)}, {Text: "z"}}
	cols := []FitColumn{{Header: "a", Texts: slices.Clone(long)}, {Header: "b", Texts: slices.Clone(long)}, {Header: "c", Texts: slices.Clone(long)}}

	var calls int

	got := FitWidths(cols, fakeMeasure(&calls), nil, FitLimits{Pad: testPad, Min: testMin, Max: 100})
	if calls != 2*len(cols) {
		t.Errorf("measure calls = %d, want the header and one text per column (%d)", calls, 2*len(cols))
	}

	for i, w := range got {
		if w != 100 {
			t.Errorf("column %d width = %v, want the cap 100", i, w)
		}
	}
}

// A fit never measures more than its budget, however many columns there
// are; under the budget it equals measuring everything.
func TestFitWidthsMeasureBudget(t *testing.T) {
	lim := FitLimits{Pad: testPad, Min: testMin, Max: 1000}.WithDefaults()

	for _, n := range []int{10_000, 512} {
		rng := rand.New(rand.NewPCG(3, uint64(n)))
		cols := randomColumns(rng, n, 2)

		var calls, naiveCalls int

		got := FitWidths(cloneColumns(cols), fakeMeasure(&calls), nil, lim)

		// The average-width estimate costs one measure per font.
		if calls > lim.Measures+3 {
			t.Errorf("%d columns: %d measure calls, budget %d", n, calls, lim.Measures)
		}

		if n == 512 && !slices.Equal(got, naiveFit(cols, fakeMeasure(&naiveCalls), lim)) {
			t.Errorf("512 columns (under the budget): widths differ from measuring everything")
		}
	}
}

// Under the budget every text is measured, even when one column holds most
// of them (30 columns, column 0 with 200 distinct texts).
func TestFitWidthsUnevenColumnsUnderBudget(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 9))
	cols := randomColumns(rng, 30, 2)
	cols[0].Texts = nil

	// 200 narrow texts ("U" is the narrowest rune), longest first, then
	// one short wide text ("C" is the widest) that sorts after the first
	// 68 texts, a 30th of the budget.
	for i := range 200 {
		cols[0].Texts = append(cols[0].Texts, FitCell{Text: strings.Repeat("U", 30+i)})
	}

	cols[0].Texts = append(cols[0].Texts, FitCell{Text: strings.Repeat("C", 80)})

	lim := FitLimits{Pad: testPad, Min: testMin, Max: 1000}.WithDefaults()

	var calls, naiveCalls int

	got := FitWidths(cloneColumns(cols), fakeMeasure(&calls), nil, lim)
	if want := naiveFit(cols, fakeMeasure(&naiveCalls), lim); !slices.Equal(got, want) {
		t.Errorf("widths differ from measuring everything:\n got %v\nwant %v", got, want)
	}
}

// Cached widths cost no budget.
func TestFitWidthsKnownIsFree(t *testing.T) {
	cols := []FitColumn{{Header: "h", Texts: []FitCell{{Text: "abc"}, {Text: "de"}}}}
	known := func(FitCell) (float64, bool) { return 10, true }

	var calls int
	if got := FitWidths(cols, fakeMeasure(&calls), known, FitLimits{Measures: 1}); calls != 0 || got[0] != 48 {
		t.Errorf("calls %d, width %v", calls, got[0])
	}
}

func TestFitSampleRows(t *testing.T) {
	const cells = 20_000

	cases := []struct{ rows, cols, want int }{
		{5000, 100, 200},     // control: 200 × 100 = cells, at the row cap
		{5000, 101, 198},     // crossing the cell bound
		{5000, 10_000, 2},    // wide results sample two rows
		{5000, 1_000_000, 1}, // always at least one row
		{50, 10, 50},         // fewer rows than the cap
		{0, 10, 0},           // nothing to sample
		{5000, 0, 200},       // no columns
	}

	for _, c := range cases {
		if got := FitSampleRows(c.rows, c.cols, 200, cells); got != c.want {
			t.Errorf("FitSampleRows(%d, %d) = %d, want %d", c.rows, c.cols, got, c.want)
		}
	}
}

func TestClipFitText(t *testing.T) {
	const n = 256

	exact := strings.Repeat("a", n)
	if got := ClipFitText(exact, n); got != exact {
		t.Errorf("text of exactly %d bytes was cut to %d", n, len(got))
	}

	// "é" is two bytes: the cut at byte 256 falls inside it.
	multi := strings.Repeat("a", n-1) + "é" + "z"
	if got := ClipFitText(multi, n); got != strings.Repeat("a", n-1) {
		t.Errorf("multibyte cut = %q…, len %d", got[len(got)-3:], len(got))
	}

	if got := ClipFitText(exact+"b", n); got != exact {
		t.Errorf("one byte over: len %d", len(got))
	}
}

func TestDividerColumnAt(t *testing.T) {
	edges := []DividerEdge{
		{Right: 40, Resizable: false}, // fixed gutter
		{Right: 160, Resizable: true}, // col 1
		{Right: 280, Resizable: true}, // col 2
	}

	tests := []struct {
		name string
		x    float64
		want int
	}{
		{"fixed gutter edge ignored", 40, -1},
		{"col 1 exact edge", 160, 1},
		{"col 1 left slop boundary", 155, 1},
		{"col 1 right slop boundary", 165, 1},
		{"outside col 1 slop", 165.1, -1},
		{"middle of col 2 title", 220, -1},
		{"last col edge", 280, 2},
		{"past last col slop", 286, -1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DividerColumnAt(tc.x, edges, 5); got != tc.want {
				t.Errorf("DividerColumnAt(%v) = %d, want %d", tc.x, got, tc.want)
			}
		})
	}

	// Closest edge wins when two resizable columns are very narrow.
	tight := []DividerEdge{{Right: 20, Resizable: true}, {Right: 26, Resizable: true}}
	if got := DividerColumnAt(24, tight, 5); got != 1 {
		t.Errorf("tie-break closer right edge = %d, want 1", got)
	}
}

func TestFitWidthsExtra(t *testing.T) {
	cols := []FitColumn{{
		Header: "n",
		Texts: []FitCell{
			{Text: "12345.6", Extra: 20},
			{Text: "0.125"},
			{Text: "12345.6", Extra: 10},
		},
	}}

	var calls int

	lim := FitLimits{Pad: testPad, Min: 10, Max: 500}.WithDefaults()
	got := FitWidths(cols, fakeMeasure(&calls), nil, lim)
	want := fakeMeasure(new(int))(FitCell{Text: "12345.6"}) + 20 + testPad
	if got[0] != want {
		t.Errorf("FitWidths with Extra = %v, want %v", got[0], want)
	}
}

// ClipFitText with a negative limit returns "" instead of panicking.
func TestClipFitTextNegativeLimitIsEmpty(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("ClipFitText panicked on negative limit: %v", r)
		}
	}()

	got := ClipFitText("abc", -1)
	if got != "" {
		t.Fatalf("ClipFitText(\"abc\", -1) = %q, want \"\"", got)
	}
}

// FitWidths takes a negative FitLimits.TextBytes without panicking.
func TestFitWidthsNegativeTextBytesDoesNotPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("FitWidths panicked when FitLimits.TextBytes < 0: %v", r)
		}
	}()

	cols := []FitColumn{{
		Header: "col",
		Texts:  []FitCell{{Text: "hello"}},
	}}
	_ = FitWidths(cols, func(c FitCell) float64 {
		return float64(len(c.Text)) * 7
	}, nil, FitLimits{TextBytes: -1})
}

// ClipFitText of invalid UTF-8 (continuation bytes, which AppKit draws as
// one replacement glyph each) cuts at most utf8.UTFMax-1 bytes below the
// limit instead of walking back to nothing.
func TestClipFitTextClipsInvalidBytesAtTheLimit(t *testing.T) {
	// Raw binary or malformed UTF-8 (300 continuation bytes) renders in AppKit as
	// 300 U+FFFD replacement glyphs via nsString, yet ClipFitText walks n all the
	// way back to 0 instead of clipping at most utf8.UTFMax-1 (3) trailing bytes.
	in := strings.Repeat("\x80", 300)
	got := ClipFitText(in, 256)
	if len(got) < 253 {
		t.Fatalf("ClipFitText(300x0x80, 256) returned len=%d (%q), want >= 253 bytes", len(got), got)
	}
}
