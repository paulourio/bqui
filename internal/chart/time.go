package chart

import (
	"math"
	"time"
)

// TimeOptions shape a time axis.
type TimeOptions struct {
	Nice      bool
	WeekStart time.Weekday // zero value Sunday, BigQuery's WEEK default
	Clock12   bool         // "3 PM", "3:05 PM" instead of the default "15:00", "15:05"
	// TimeOfDay is for TIME values, microseconds since midnight: the
	// domain is clamped to [00:00, 24:00], steps go up to 12 hours,
	// labels never name a date (midnight reads "00:00", the end "24:00"),
	// and the zone is UTC.
	TimeOfDay bool
}

// bounds is the range a domain is clamped to.
func (o TimeOptions) bounds() (lo, hi float64) {
	if o.TimeOfDay {
		return 0, usPerDay
	}

	return minTimeMicro, maxTimeMicro
}

const (
	// maxTimeIterations guards each tick walk; a normal walk takes at most
	// about 50 ticks × 24 hourly candidates. At the guard the walk returns
	// the ticks found so far.
	maxTimeIterations = 10000
	// The axis covers BigQuery's TIMESTAMP range, 0001-01-01 to
	// 9999-12-31, in Unix microseconds; domains are clamped to it.
	minTimeMicro = -62135596800e6
	maxTimeMicro = 253402300799999999
	// subMilliMicro is where 500 µs and 1 ms are equally near in ratio.
	subMilliMicro = 707.1067811865476

	usPerSecond = 1e6
	usPerMinute = 60 * usPerSecond
	usPerHour   = 60 * usPerMinute
	usPerDay    = 24 * usPerHour
)

type timeKind uint8

const (
	fixedStep timeKind = iota // n µs, aligned in local time
	hourStep
	dayStep
	weekStep
	monthStep
	yearStep
)

// timeStep is one tick interval; approx is its length in µs, used only to
// choose a step (a month counts 30 days, a year 365).
type timeStep struct {
	kind   timeKind
	n      int64
	approx float64
}

var timeSteps = func() []timeStep {
	var out []timeStep

	for _, us := range []int64{1e3, 2e3, 5e3, 1e4, 2e4, 5e4, 1e5, 2e5, 5e5, 1e6, 5e6, 15e6, 30e6, 60e6, 300e6, 900e6, 1800e6} {
		out = append(out, timeStep{fixedStep, us, float64(us)})
	}

	for _, h := range []int64{1, 3, 6, 12} {
		out = append(out, timeStep{hourStep, h, float64(h) * usPerHour})
	}

	out = append(out,
		timeStep{dayStep, 1, usPerDay}, timeStep{dayStep, 2, 2 * usPerDay},
		timeStep{weekStep, 1, 7 * usPerDay},
		timeStep{monthStep, 1, 30 * usPerDay}, timeStep{monthStep, 3, 90 * usPerDay})

	for y := int64(1); y <= 5000; y *= 10 {
		for _, f := range []int64{1, 2, 5} {
			out = append(out, timeStep{yearStep, y * f, float64(y*f) * 365 * usPerDay})
		}
	}

	return out
}()

// timeCandidates lists steps for a raw step of raw µs: the closest in
// ratio first, then up to maxDurSteps-1 coarser ones.
func timeCandidates(raw float64, o TimeOptions) []timeStep {
	var out []timeStep

	if raw < subMilliMicro {
		st, _ := tickStep(0, max(raw, 1), 1) // µs decimals below a millisecond
		for st.value() < 1e3 && len(out) < maxDurSteps {
			if us := st.value(); us >= 1 {
				out = append(out, timeStep{fixedStep, int64(us), us})
			}

			st = st.next()
		}

		out = append(out, timeSteps...)
	} else {
		approx := make([]float64, len(timeSteps))
		for i, s := range timeSteps {
			approx[i] = s.approx
		}

		out = timeSteps[closest(approx, raw):]
	}

	if o.TimeOfDay {
		out = clockSteps(out)
	}

	return out[:min(len(out), maxDurSteps)]
}

// clockSteps keeps the steps of at most 12 hours, or the 12-hour step
// when none is left.
func clockSteps(steps []timeStep) []timeStep {
	var out []timeStep

	for _, s := range steps {
		if s.kind == fixedStep || s.kind == hourStep {
			out = append(out, s)
		}
	}

	if len(out) == 0 {
		out = append(out, timeStep{hourStep, 12, 12 * usPerHour})
	}

	return out
}

// localDate is local midnight of the date y-m-d (normalized, so d may
// overflow the month). When midnight falls in a DST gap, time.Date
// returns an instant of the previous day; the first instant of the
// requested day is then the end of that zone period.
func localDate(y int, m time.Month, d int, loc *time.Location) time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	want := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)

	if t.Day() != want.Day() || t.Month() != want.Month() || t.Year() != want.Year() {
		_, end := t.ZoneBounds()
		if !end.IsZero() {
			return end.In(loc)
		}
	}

	return t
}

// hourStart is the local start of the hour holding t.
func hourStart(t time.Time) time.Time {
	return t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
}

// floor is the latest kept boundary of s at or before t (walking back a
// bounded number of candidates for filtered steps).
func (s timeStep) floor(t time.Time, o TimeOptions) time.Time {
	y, m, d := t.Date()

	switch s.kind {
	case hourStep:
		h := hourStart(t)
		for range 24 {
			if s.keep(h) {
				break
			}

			h = hourStart(h.Add(-time.Minute))
		}

		return h
	case dayStep:
		return localDate(y, m, d-(d-1)%int(s.n), t.Location())
	case weekStep:
		back := (int(t.Weekday()) - int(o.WeekStart) + 7) % 7

		return localDate(y, m, d-back, t.Location())
	case monthStep:
		return localDate(y, m-time.Month((int(m)-1)%int(s.n)), 1, t.Location())
	case yearStep:
		return localDate(y-y%int(s.n), 1, 1, t.Location())
	default:
		_, off := t.Zone()
		us := t.UnixMicro() + int64(off)*usPerSecond
		us -= ((us % s.n) + s.n) % s.n

		return time.UnixMicro(us - int64(off)*usPerSecond).In(t.Location())
	}
}

// next is the candidate after t; keep filters candidates.
func (s timeStep) next(t time.Time) time.Time {
	y, m, d := t.Date()

	switch s.kind {
	case hourStep:
		// Across a 30-minute DST shift the local hour start can fall
		// back before t or onto :30; such hours have no tick.
		n := t
		for range 3 {
			n = hourStart(n.Add(time.Hour))
			if n.After(t) && n.Minute() == 0 {
				break
			}
		}

		return n
	case dayStep:
		return localDate(y, m, d+1, t.Location())
	case weekStep:
		return localDate(y, m, d+7, t.Location())
	case monthStep:
		return localDate(y, m+1, 1, t.Location())
	case yearStep:
		return localDate(y+int(s.n), 1, 1, t.Location())
	default:
		return t.Add(time.Duration(s.n) * time.Microsecond)
	}
}

func (s timeStep) keep(t time.Time) bool {
	switch s.kind {
	case hourStep:
		return t.Hour()%int(s.n) == 0 && t.Minute() == 0
	case dayStep:
		return (t.Day()-1)%int(s.n) == 0
	case monthStep:
		return (int(t.Month())-1)%int(s.n) == 0
	default:
		return true
	}
}

// walk lists the candidates from start that keep accepts in [lo, hi],
// strictly increasing, visiting at most limit candidates; ok is false
// over MaxTicks.
func walk(start time.Time, lo, hi int64, keep func(time.Time) bool, next func(time.Time) time.Time, limit int) ([]time.Time, bool) {
	var out []time.Time

	t := start
	for range limit {
		us := t.UnixMicro()
		if us > hi {
			break
		}

		if us >= lo && keep(t) && (len(out) == 0 || t.After(out[len(out)-1])) {
			if len(out) == MaxTicks {
				return nil, false
			}

			out = append(out, t)
		}

		t = next(t)
	}

	return out, true
}

// TimeAxis lays out a time axis over d, in Unix microseconds, with
// calendar steps in loc (nil means UTC): milliseconds to minutes aligned
// in local time, local hours, days, weeks starting on o.WeekStart,
// months, quarters and years. Steps stay on local boundaries across DST
// changes: a fall-back night has two 1:00 ticks, a spring-forward night
// none at 2:00, and a day whose midnight is skipped starts at its first
// instant. Labels drop redundant parts: an hour tick at midnight reads
// "Nov 29", January among months reads "2026".
func TimeAxis(d Domain, loc *time.Location, sp Space, o TimeOptions) Axis {
	ext, ok := sp.extent()
	if !ok || !d.valid() {
		return Axis{}
	}

	if loc == nil || o.TimeOfDay {
		loc = time.UTC
	}

	lo, hi := prepareTime(d, o)
	guess := timeCandidates((hi-lo)/float64(targetCount(ext, sp.labelSize("00:00"), sp.gap())), o)[0]
	w0 := max(sp.labelSize(timeLabel(timeOf(lo, loc), guess, o)), sp.labelSize(timeLabel(timeOf(hi, loc), guess, o)))

	return sp.fit(ext, w0, func(n int) layout {
		return timeLayout(lo, hi, n, loc, o)
	})
}

func timeOf(us float64, loc *time.Location) time.Time {
	return time.UnixMicro(int64(us)).In(loc)
}

// prepareTime clamps d to the TIMESTAMP range (a day for TimeOfDay) and
// widens a span under 1 µs to ±1 s.
func prepareTime(d Domain, o TimeOptions) (float64, float64) {
	bmin, bmax := o.bounds()
	lo := min(max(math.Floor(d.Min), bmin), bmax)
	hi := min(max(math.Ceil(d.Max), bmin), bmax)

	if hi-lo < 1 {
		lo, hi = max(lo-usPerSecond, bmin), min(hi+usPerSecond, bmax)
	}

	return lo, hi
}

func timeLayout(lo, hi float64, n int, loc *time.Location, o TimeOptions) layout {
	for _, s := range timeCandidates((hi-lo)/float64(n), o) {
		nlo, nhi := lo, hi
		if o.Nice {
			nlo, nhi = niceTime(lo, hi, s, loc, o)
		}

		start := s.floor(timeOf(nlo, loc), o)

		ts, ok := walk(start, int64(nlo), int64(nhi), s.keep, s.next, maxTimeIterations)
		if !ok {
			continue
		}

		values := make([]float64, len(ts))
		labels := make([]string, len(ts))

		for i, t := range ts {
			values[i], labels[i] = float64(t.UnixMicro()), timeLabel(t, s, o)
		}

		return layout{lo: nlo, hi: nhi, values: values, labels: labels, step: s.approx}
	}

	return layout{lo: lo, hi: hi}
}

// niceTime extends [lo, hi] to boundaries of s inside the TIMESTAMP range
// (a day for TimeOfDay).
func niceTime(lo, hi float64, s timeStep, loc *time.Location, o TimeOptions) (float64, float64) {
	bmin, bmax := o.bounds()
	if f := float64(s.floor(timeOf(lo, loc), o).UnixMicro()); f >= bmin {
		lo = f
	}

	end := s.floor(timeOf(hi, loc), o)
	for range 4 { // filtered steps may need a few candidates
		if float64(end.UnixMicro()) >= hi && s.keep(end) {
			break
		}

		end = s.next(end)
	}

	if e := float64(end.UnixMicro()); e >= hi && e <= bmax {
		hi = e
	}

	return lo, hi
}

type timeLevel uint8

const (
	levelMicro timeLevel = iota
	levelMilli
	levelSecond
	levelMinute
	levelHour
	levelDay
	levelMonth
	levelYear
)

func (s timeStep) level() timeLevel {
	switch s.kind {
	case hourStep:
		return levelHour
	case dayStep, weekStep:
		return levelDay
	case monthStep:
		return levelMonth
	case yearStep:
		return levelYear
	default:
		switch {
		case s.n < 1e3:
			return levelMicro
		case s.n < usPerSecond:
			return levelMilli
		case s.n < usPerMinute:
			return levelSecond
		default:
			return levelMinute
		}
	}
}

// aligned reports whether t starts a unit of the next coarser level.
func aligned(t time.Time, l timeLevel) bool {
	switch l {
	case levelMicro:
		return t.Nanosecond()%int(time.Millisecond) == 0
	case levelMilli:
		return t.Nanosecond() == 0
	case levelSecond:
		return t.Second() == 0
	case levelMinute:
		return t.Minute() == 0
	case levelHour:
		// A day start: midnight, or 01:00 when DST skipped midnight.
		return t.Hour() == 0 || t.Add(-time.Microsecond).Day() != t.Day()
	case levelDay:
		return t.Day() == 1
	case levelMonth:
		return t.Month() == time.January
	default:
		return false
	}
}

// timeLabel formats t at the step's level, or a coarser one while t is
// aligned to it.
func timeLabel(t time.Time, s timeStep, o TimeOptions) string {
	top := levelYear
	if o.TimeOfDay {
		top = levelHour // a TIME has no date

		if t.UnixMicro() == usPerDay {
			return map[bool]string{false: "24:00", true: "12 AM"}[o.Clock12]
		}
	}

	l := s.level()
	for l < top && aligned(t, l) {
		l++
	}

	switch l {
	case levelMicro:
		return t.Format(".000000")
	case levelMilli:
		return t.Format(".000")
	case levelSecond:
		return t.Format(":05")
	case levelMinute:
		if o.Clock12 {
			return t.Format("3:04 PM")
		}

		return t.Format("15:04")
	case levelHour:
		if o.Clock12 {
			return t.Format("3 PM")
		}

		return t.Format("15") + ":00"
	case levelDay:
		return t.Format("Jan 2")
	case levelMonth:
		return t.Format("Jan")
	default:
		return t.Format("2006")
	}
}
