package search

import (
	"strconv"
	"strings"
	"time"
)

// MaxAge bounds a time window's offsets: 20 years, leap days included. A
// longer offset is malformed and adds no term, as past:abc does, rather
// than being cut to a shorter span the user did not type.
const MaxAge = 7305 * 24 * time.Hour

// JobHistoryDays is about how long BigQuery keeps job history: a job
// list's window reaching further back gets a note (Box.Note).
const JobHistoryDays = 180

// reachesBefore reports whether an offset of w lies more than d back.
func (w Window) reachesBefore(d time.Duration) bool { return w.Since > d || w.Until > d }

// Window is a time window relative to now: times after now-Since (no lower
// bound when Since is 0) and up to now-Until (no upper bound when Until is
// 0). past:10h is {Since: 10h}; between:30d-15d is {Since: 30d, Until: 15d}.
type Window struct {
	Since, Until time.Duration
}

// IsZero reports whether w constrains nothing.
func (w Window) IsZero() bool { return w == Window{} }

// Empty reports whether no time fits w, as past:1d between:30d-15d.
func (w Window) Empty() bool { return w.Since > 0 && w.Since <= w.Until }

// Bounds resolves w at now: the earliest and latest times, each zero when
// unbounded. For jobs they are jobs.list's minCreationTime and
// maxCreationTime.
func (w Window) Bounds(now time.Time) (minTime, maxTime time.Time) {
	if w.Since > 0 {
		minTime = now.Add(-w.Since)
	}

	if w.Until > 0 {
		maxTime = now.Add(-w.Until)
	}

	return minTime, maxTime
}

// contains reports whether t falls in w resolved at now. A zero time is in
// no window but the zero one. Times and bounds compare at millisecond
// precision, as BigQuery keeps times and as the catalog compares them
// (catalog.TimeWindow.Matches), so a tree and the catalog agree at a bound.
func (w Window) contains(t, now time.Time) bool {
	if w.IsZero() {
		return true
	}

	if t.IsZero() || w.Empty() {
		return false
	}

	lo, hi := w.Bounds(now)
	t = t.Truncate(time.Millisecond)

	return (lo.IsZero() || !t.Before(lo.Truncate(time.Millisecond))) && (hi.IsZero() || !t.After(hi.Truncate(time.Millisecond)))
}

// containsEither reports whether created or modified falls in w at now.
func (w Window) containsEither(created, modified, now time.Time) bool {
	if w.IsZero() {
		return true
	}

	return !created.IsZero() && w.contains(created, now) || !modified.IsZero() && w.contains(modified, now)
}

// hides reports whether a -between: window w drops a row whose primary
// time is primary. A row without one is never hidden.
func (w Window) hides(primary, now time.Time) bool {
	return !primary.IsZero() && w.contains(primary, now)
}

// intersect narrows w by v: both must hold.
func (w Window) intersect(v Window) Window {
	if v.Since > 0 && (w.Since == 0 || v.Since < w.Since) {
		w.Since = v.Since
	}

	w.Until = max(w.Until, v.Until)

	return w
}

// isWindow reports whether field is a time-window qualifier.
func isWindow(field string) bool { return field == "past" || field == "between" }

// parseAge reads an age such as 10h or 30d (units m, h, d, w) of at most
// MaxAge. ok is false for anything else, so a value being typed adds no
// constraint.
func parseAge(s string) (time.Duration, bool) {
	if len(s) < 2 {
		return 0, false
	}

	var unit time.Duration

	switch s[len(s)-1] {
	case 'm':
		unit = time.Minute
	case 'h':
		unit = time.Hour
	case 'd':
		unit = 24 * time.Hour
	case 'w':
		unit = 7 * 24 * time.Hour
	default:
		return 0, false
	}

	digits := s[:len(s)-1]
	if digits[0] == '+' || digits[0] == '-' {
		return 0, false
	}

	n, err := strconv.ParseUint(digits, 10, 32)
	if err != nil {
		return 0, false
	}

	if time.Duration(n) > MaxAge/unit {
		return 0, false
	}

	return time.Duration(n) * unit, true
}

// parseWindow reads a past: or between: value; ok is false when it is
// malformed or selects no span: past:0h, or between: with equal ends
// (between:15d-15d, between:2w-14d), a point no time fits.
func parseWindow(field, value string) (Window, bool) {
	switch field {
	case "past":
		d, ok := parseAge(value)
		return Window{Since: d}, ok && d > 0
	case "between":
		a, b, found := strings.Cut(value, "-")
		if !found {
			return Window{}, false
		}

		da, okA := parseAge(a)
		db, okB := parseAge(b)
		w := Window{Since: max(da, db), Until: min(da, db)}

		return w, okA && okB && w.Since > w.Until
	}

	return Window{}, false
}
