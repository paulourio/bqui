package datefmt

import (
	"strconv"
	"time"
)

const (
	day              = 24 * time.Hour // used by tests
	secondsPerMinute = 60
	secondsPerHour   = 3600
	secondsPerDay    = 86400
)

// Relative writes how far instant t is from now, in English and rounded
// down to the largest whole unit: "just now" under a minute, then "12 min
// ago", "3 h ago", "2 days ago", "5 months ago" (30-day months up to a
// year) and "2 years ago" (365-day years); a future t reads "in 3 h".
func Relative(t, now time.Time) string {
	past := !t.After(now)

	hi, lo := now, t
	if !past {
		hi, lo = t, now
	}

	secs := uint64(hi.Unix()) - uint64(lo.Unix()) //nolint:gosec // modular unsigned difference for hi >= lo
	if hi.Nanosecond() < lo.Nanosecond() {
		secs--
	}

	switch {
	case secs < secondsPerMinute:
		return "just now"
	case secs < secondsPerHour:
		return ago(secs/secondsPerMinute, "min", "min", past)
	case secs < secondsPerDay:
		return ago(secs/secondsPerHour, "h", "h", past)
	}

	return agoDays(secs/secondsPerDay, past)
}

// RelativeDays writes a date days away from today (negative: in the
// past): "today", "yesterday", "tomorrow", then as Relative does from two
// days on.
func RelativeDays(days int) string {
	switch days {
	case 0:
		return "today"
	case -1:
		return "yesterday"
	case 1:
		return "tomorrow"
	}

	if days < 0 {
		return agoDays(-uint64(days), true) //nolint:gosec // two's complement magnitude handles math.MinInt
	}

	return agoDays(uint64(days), false)
}

// DaysBetween is the number of calendar days from date a to date b (both
// read by their year, month and day only).
func DaysBetween(a, b time.Time) int {
	da := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.UTC)
	db := time.Date(b.Year(), b.Month(), b.Day(), 0, 0, 0, 0, time.UTC)

	return int((db.Unix() - da.Unix()) / secondsPerDay)
}

func agoDays(days uint64, past bool) string {
	switch {
	case days < 30:
		return ago(days, "day", "days", past)
	case days < 365:
		return ago(min(days/30, 11), "month", "months", past)
	default:
		return ago(days/365, "year", "years", past)
	}
}

func ago(n uint64, one, many string, past bool) string {
	unit := many
	if n == 1 {
		unit = one
	}

	s := strconv.FormatUint(n, 10) + " " + unit
	if past {
		return s + " ago"
	}

	return "in " + s
}
