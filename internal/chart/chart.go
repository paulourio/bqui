// Package chart computes what a chart view draws, without drawing it:
// scales from data to pixels, axis ticks with labels that fit the pixel
// extent, and series downsampled to the pixel width.
// Labels are formatted by numfmt. It is UI-agnostic and tested on Linux.
//
// Axis functions are cheap and bounded (at most MaxFitPasses layouts of
// at most MaxTicks labels), so a view may call them during layout.
// Functions proportional to the data say so and run off the main thread.
//
// Every input is bounded: MaxTicks ticks per axis, MaxExtentPx points of
// axis length, MaxInputPoints values read from a series, MaxLabelRunes
// runes measured per label.
package chart

import (
	"math"
	"unicode/utf8"
)

// Limits.
const (
	// MaxTicks caps the ticks of one axis.
	MaxTicks = 50
	// MaxExtentPx caps the axis length; longer extents are clamped, and
	// zero, negative or non-finite ones give an axis without ticks.
	MaxExtentPx = 65536
	// MaxInputPoints caps the values read from one series (16 MiB of x, y
	// pairs); the rest are ignored and the caller says so.
	MaxInputPoints = 1 << 20
	// MaxFitPasses caps the layouts tried while fitting labels.
	MaxFitPasses = 4
	// MaxLabelRunes caps the runes of a label that are measured: a longer
	// label (category labels come from STRING cells) is measured, and
	// should be drawn, as ClipLabel returns it.
	MaxLabelRunes = 256
)

const (
	defaultRunePx   = 7  // horizontal label width per rune without LabelPx
	defaultHeightPx = 14 // vertical label height without LabelPx
	defaultGapPx    = 12
)

// Domain is a closed range of data values, Min ≤ Max, both finite.
type Domain struct{ Min, Max float64 }

func (d Domain) valid() bool {
	return !math.IsNaN(d.Min) && !math.IsNaN(d.Max) && !math.IsInf(d.Min, 0) && !math.IsInf(d.Max, 0) && d.Min <= d.Max
}

// DomainOf is the range of the finite values of vs (NaN and ±Inf are
// skipped), reading at most MaxInputPoints of them; ok is false when none
// is finite. It is proportional to len(vs): call it off the main thread.
func DomainOf(vs []float64) (d Domain, ok bool) {
	vs = vs[:min(len(vs), MaxInputPoints)]
	d = Domain{Min: math.Inf(1), Max: math.Inf(-1)}

	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}

		d.Min, d.Max, ok = min(d.Min, v), max(d.Max, v), true
	}

	if !ok {
		return Domain{}, false
	}

	return d, true
}

// Scale maps a domain onto the pixel range From → To; To < From flips a
// vertical axis. A zero-span domain maps every value to the middle, and a
// zero-extent range (From == To) maps every value to From.
type Scale struct {
	Domain   Domain
	From, To float64
	// Log maps log10 of the value linearly; Domain.Min must be > 0. Pos
	// of a value ≤ 0 or NaN is NaN; Value inverts Pos.
	Log bool
}

// Pos is the pixel position of v.
func (s Scale) Pos(v float64) float64 {
	if s.Log {
		return s.logPos(v)
	}

	if s.To == s.From {
		return s.From
	}

	if span := s.Domain.Max - s.Domain.Min; !math.IsInf(span, 0) {
		if span == 0 {
			return (s.From + s.To) / 2
		}

		if diff := v - s.Domain.Min; !math.IsInf(diff, 0) {
			return s.From + diff/span*(s.To-s.From)
		}
	}

	span := s.Domain.Max/2 - s.Domain.Min/2 // halves: the span may overflow
	if span == 0 {
		return (s.From + s.To) / 2
	}

	return s.From + (v/2-s.Domain.Min/2)/span*(s.To-s.From)
}

// Value is the data value at pixel px, the inverse of Pos.
func (s Scale) Value(px float64) float64 {
	if s.To == s.From {
		return s.Domain.Min
	}

	t := (px - s.From) / (s.To - s.From)
	if s.Log {
		return s.logValue(t)
	}

	if span := s.Domain.Max - s.Domain.Min; !math.IsInf(span, 0) {
		return s.Domain.Min + t*span
	}

	// The span overflows: interpolate the halves, so a value inside the
	// domain stays finite.
	return 2 * ((s.Domain.Min/2)*(1-t) + (s.Domain.Max/2)*t)
}

// logPos is Pos on a log10 scale; NaN for v ≤ 0, NaN or a domain that
// does not start above zero.
func (s Scale) logPos(v float64) float64 {
	if !(v > 0) || !(s.Domain.Min > 0) {
		return math.NaN()
	}

	lo, hi := log10(s.Domain.Min), log10(s.Domain.Max)
	if hi == lo {
		return (s.From + s.To) / 2
	}

	return s.From + (log10(v)-lo)/(hi-lo)*(s.To-s.From)
}

// logValue is the value at fraction t of a log10 scale.
func (s Scale) logValue(t float64) float64 {
	if !(s.Domain.Min > 0) {
		return math.NaN()
	}

	lo, hi := log10(s.Domain.Min), log10(s.Domain.Max)

	return pow10(lo + t*(hi-lo))
}

// Space is the room an axis has for its labels.
type Space struct {
	ExtentPx float64 // axis length in points
	Vertical bool
	// LabelPx measures a label along the axis: width when horizontal,
	// height when vertical. Nil means 7 pt per rune horizontally and
	// 14 pt vertically.
	LabelPx func(string) float64
	GapPx   float64 // minimum room between labels; 0 means 12 pt
}

// extent is the clamped axis length; ok is false when there is no room.
func (sp Space) extent() (float64, bool) {
	e := sp.ExtentPx
	if math.IsNaN(e) || math.IsInf(e, 0) || e <= 0 {
		return 0, false
	}

	return min(e, MaxExtentPx), true
}

// ClipLabel is s cut to MaxLabelRunes runes with an ellipsis, or s when
// it is not longer. It reads at most MaxLabelRunes+1 runes of s.
func ClipLabel(s string) string {
	n := 0
	for i := range s {
		if n == MaxLabelRunes {
			return s[:i] + "…"
		}

		n++
	}

	return s
}

func (sp Space) labelSize(s string) float64 {
	s = ClipLabel(s)
	if sp.LabelPx != nil {
		return sp.LabelPx(s)
	}

	if sp.Vertical {
		return defaultHeightPx
	}

	return defaultRunePx * float64(utf8.RuneCountInString(s))
}

func (sp Space) gap() float64 {
	if sp.GapPx > 0 {
		return sp.GapPx
	}

	return defaultGapPx
}

func (sp Space) widest(labels []string) float64 {
	w := 0.0
	for _, l := range labels {
		w = max(w, sp.labelSize(l))
	}

	return w
}

func (sp Space) scale(lo, hi, ext float64) Scale {
	if sp.Vertical {
		return Scale{Domain: Domain{lo, hi}, From: ext, To: 0}
	}

	return Scale{Domain: Domain{lo, hi}, From: 0, To: ext}
}

// Tick is one axis tick.
type Tick struct {
	Value float64
	Pos   float64 // pixels along the axis
	Label string
}

// Axis is a laid-out axis.
type Axis struct {
	Scale Scale  // the final domain mapped onto [0, ExtentPx], flipped when Vertical
	Ticks []Tick // strictly increasing, inside Scale.Domain, at most MaxTicks
	// Step is the spacing between ticks, in data units on Linear,
	// TimeAxis (approximate, for calendar steps) and DurationAxis. On a
	// Log10 axis it counts decades between ticks instead: 1 when every
	// decade shows, with or without its 2× and 5× ticks, k when every
	// k-th decade shows, also when only the middle one of those ticks is
	// kept. A Log10 axis that falls back to linear ticks reports their
	// spacing in data units, or 0 when even linear steps cannot index a
	// subnormal domain and a single tick is kept.
	Step float64
}

// layout is one attempt at ticks for a target count.
type layout struct {
	lo, hi float64
	values []float64
	labels []string
	step   float64
	log    bool // values sit on a log10 scale
}

// targetCount is how many labels of size w fit along ext.
func targetCount(ext, w, gap float64) int {
	n := math.Floor(ext / (w + gap))
	if !(n >= 1) { // also NaN
		return 1
	}

	return int(min(n, MaxTicks))
}

// fit lays out ticks with the largest target count whose labels do not
// overlap, starting from labels of size w0 and trying at most
// MaxFitPasses counts.
func (sp Space) fit(ext, w0 float64, lay func(n int) layout) Axis {
	gap := sp.gap()
	n := targetCount(ext, w0, gap)

	var (
		l       layout
		sc      Scale
		overlap bool
	)

	for range MaxFitPasses {
		l = lay(n)
		sc = sp.scale(l.lo, l.hi, ext)
		sc.Log = l.log
		room := minSpacing(sc, l.values)
		need := sp.widest(l.labels) + gap

		if overlap = room < need; !overlap || n == 1 {
			break
		}

		n = max(1, min(n-1, int(float64(n)*room/need)))
	}

	ticks := make([]Tick, len(l.values))
	for i, v := range l.values {
		ticks[i] = Tick{Value: v, Pos: sc.Pos(v), Label: l.labels[i]}
	}

	// Asked for one tick, a layout whose labels still overlap (a nice step
	// can give more values) keeps one tick: the one nearest the middle.
	if overlap && n == 1 && len(ticks) > 1 {
		ticks = []Tick{nearestMiddle(ticks, (sc.From+sc.To)/2)}
	}

	return Axis{Scale: sc, Ticks: ticks, Step: l.step}
}

// nearestMiddle is the tick whose position is closest to mid, the first
// of equals.
func nearestMiddle(ticks []Tick, mid float64) Tick {
	best := ticks[0]

	for _, t := range ticks[1:] {
		if math.Abs(t.Pos-mid) < math.Abs(best.Pos-mid) {
			best = t
		}
	}

	return best
}

// minSpacing is the smallest pixel distance between neighbouring values.
func minSpacing(sc Scale, vs []float64) float64 {
	room := math.Inf(1)
	for i := 1; i < len(vs); i++ {
		room = min(room, math.Abs(sc.Pos(vs[i])-sc.Pos(vs[i-1])))
	}

	return room
}

// pow10 is 10^x, the inverse of log10, scaled out of the subnormal range
// where math.Pow loses precision.
func pow10(x float64) float64 {
	if x < -290 {
		return math.Pow(10, x+300) * 1e-300
	}

	return math.Pow(10, x)
}
