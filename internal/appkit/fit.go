package appkit

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// TextFont selects the font TextWidth measures with.
type TextFont int

// Fonts for TextWidth.
const (
	FontRegular TextFont = iota
	FontMono
	FontHeader
)

// FitLimits bounds fitting columns to their content. Zero fields take the
// defaults (DefaultFitLimits).
type FitLimits struct {
	// Pad is added to each measured width; Min and Max clamp the result
	// (a column's own minimum overrides Min).
	Pad, Min, Max float64
	// Cells caps the cells sampled per fit (rows × fitted columns).
	Cells int
	// Measures caps the texts measured per fit, headers included; beyond
	// it widths are estimated from the font's average character width.
	Measures int
	// TextBytes caps the bytes of one text that are measured.
	TextBytes int
}

// DefaultFitLimits are the limits a zero FitLimits field takes. Measuring
// costs ~25 µs a text on the test VM's main thread, so 2,048 measures take
// ~55 ms there; at 12 pt any text past 256 bytes passes the 360 pt cap.
var DefaultFitLimits = FitLimits{Pad: 18, Min: 48, Max: 360, Cells: 20_000, Measures: 2_048, TextBytes: 256}

// WithDefaults returns l with zero or negative fields set to DefaultFitLimits.
func (l FitLimits) WithDefaults() FitLimits {
	d := DefaultFitLimits

	if !(l.Pad > 0) {
		l.Pad = d.Pad
	}

	if !(l.Min > 0) {
		l.Min = d.Min
	}

	if !(l.Max > 0) {
		l.Max = d.Max
	}

	if l.Cells <= 0 {
		l.Cells = d.Cells
	}

	if l.Measures <= 0 {
		l.Measures = d.Measures
	}

	if l.TextBytes <= 0 {
		l.TextBytes = d.TextBytes
	}

	return l
}

// FitCell is one text to measure and the font it renders in. Extra adds
// trailing padding in points (such as decimal-alignment inset) after
// measuring Text.
type FitCell struct {
	Text  string
	Font  TextFont
	Extra float64
}

// FitColumn is one column to fit: its header, its minimum width (0: the
// limits' Min) and the sampled texts of its cells.
type FitColumn struct {
	Header string
	Min    float64
	Texts  []FitCell
}

// FitSampleRows returns how many of rows to sample for cols columns: at
// most maxRows, and at most cells cells in all (at least one row).
func FitSampleRows(rows, cols, maxRows, cells int) int {
	n := maxRows
	if cols > 0 {
		n = min(max(cells/cols, 1), maxRows)
	}

	return max(0, min(rows, n))
}

// ClipFitText returns at most the first n bytes of s, cut at a rune
// boundary (backing off at most utf8.UTFMax-1 bytes across invalid UTF-8
// continuation runs).
func ClipFitText(s string, n int) string {
	if n <= 0 {
		return ""
	}

	if len(s) <= n {
		return s
	}

	orig := n
	floor := max(0, n-(utf8.UTFMax-1))

	for n > floor && !utf8.RuneStart(s[n]) {
		n--
	}

	if !utf8.RuneStart(s[n]) {
		return s[:orig]
	}

	return s[:n]
}

// fitSample estimates a font's average character width.
const fitSample = "abcdefghijklmnopqrstuvwxyz0123456789"

// FitWidths returns each column's width: the widest of its header and its
// texts, plus Pad, clamped to [Min, Max]. measure returns a text's width;
// known, if not nil, returns widths already measured (a cache), which cost
// nothing. Each distinct text is measured once, longest first, and a
// column stops once it reaches Max. When the headers and distinct texts
// fit in lim.Measures, every one is measured and the result equals
// measuring everything. Otherwise each column may measure its share of the
// budget left (at least 4 texts), and the rest are estimated as runes ×
// the font's average character width. Texts are sorted in place.
func FitWidths(cols []FitColumn, measure func(FitCell) float64, known func(FitCell) (float64, bool), lim FitLimits) []float64 {
	lim = lim.WithDefaults()
	f := fitter{measure: measure, known: known, budget: lim.Measures}
	out := make([]float64, len(cols))

	distinct := len(cols) // headers
	for _, c := range cols {
		distinct += sortFitTexts(c.Texts)
	}

	for i, c := range cols {
		f.allot = f.budget
		if distinct > lim.Measures {
			// Each column may spend its share of what is left, at least 4.
			f.allot = min(f.budget, max(4, f.budget/(len(cols)-i)))
		}

		w := f.width(FitCell{Text: c.Header, Font: FontHeader}) + lim.Pad
		texts := c.Texts

		for j, t := range texts {
			if w >= lim.Max {
				break
			}

			if (t.Text == "" && t.Extra <= 0) || (j > 0 && t == texts[j-1]) {
				continue
			}

			if t.Text == "" {
				w = max(w, t.Extra+lim.Pad)

				continue
			}

			w = max(w, f.width(FitCell{Text: ClipFitText(t.Text, lim.TextBytes), Font: t.Font})+t.Extra+lim.Pad)
		}

		minW := c.Min
		if minW <= 0 {
			minW = lim.Min
		}

		out[i] = min(max(w, minW), max(lim.Max, minW))
	}

	return out
}

// sortFitTexts sorts texts longest first (equal texts adjacent) and returns
// how many distinct non-empty texts there are.
func sortFitTexts(texts []FitCell) int {
	slices.SortFunc(texts, func(a, b FitCell) int {
		if c := cmp.Compare(len(b.Text), len(a.Text)); c != 0 {
			return c
		}

		if c := strings.Compare(a.Text, b.Text); c != 0 {
			return c
		}

		if c := cmp.Compare(a.Font, b.Font); c != 0 {
			return c
		}

		return cmp.Compare(b.Extra, a.Extra)
	})

	n := 0

	for j, t := range texts {
		if t.Text != "" && (j == 0 || t != texts[j-1]) {
			n++
		}
	}

	return n
}

// fitter measures within a budget, then estimates.
type fitter struct {
	measure func(FitCell) float64
	known   func(FitCell) (float64, bool)
	budget  int // measures left for the whole fit
	allot   int // measures left for the current column
	avg     map[TextFont]float64
}

func (f *fitter) width(c FitCell) float64 {
	if c.Text == "" {
		return 0
	}

	if f.known != nil {
		if w, ok := f.known(c); ok {
			return w
		}
	}

	if f.allot > 0 {
		f.allot--
		f.budget--

		return f.measure(c)
	}

	return float64(utf8.RuneCountInString(c.Text)) * f.average(c.Font)
}

// average measures a font's average character width once per fit.
func (f *fitter) average(font TextFont) float64 {
	if w, ok := f.avg[font]; ok {
		return w
	}

	if f.avg == nil {
		f.avg = make(map[TextFont]float64, 3)
	}

	w := f.measure(FitCell{Text: fitSample, Font: font}) / float64(len(fitSample))
	f.avg[font] = w

	return w
}

// DividerEdge describes one visible column's right edge in header coordinates
// for double-click auto-fit hit testing.
type DividerEdge struct {
	Right     float64
	Resizable bool
}

// DividerColumnAt returns the index of the user-resizable column whose right
// edge is closest to x within slop points (-1 if none).
func DividerColumnAt(x float64, edges []DividerEdge, slop float64) int {
	best, bestDist := -1, slop+1

	for i, e := range edges {
		if !e.Resizable {
			continue
		}

		if d := math.Abs(x - e.Right); d <= slop && d < bestDist {
			best, bestDist = i, d
		}
	}

	return best
}
