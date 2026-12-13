package search

import (
	"strings"
	"testing"
	"time"
)

// TestWindowLimitIsTwentyYears: offsets up to 20 years (leap days
// included) work as typed; one day more adds no term, as a malformed
// duration does. -past: stays the complement of past: at the limit.
func TestWindowLimitIsTwentyYears(t *testing.T) {
	if want := time.Duration(20*365.25*24) * time.Hour; MaxAge != want {
		t.Fatalf("MaxAge = %v, want 20 years (%v)", MaxAge, want)
	}

	for _, c := range []struct {
		query string
		terms int
	}{
		{"past:7305d", 1},
		{"past:7306d", 0},
		{"-past:7305d", 1},
		{"-past:7306d", 0},
		{"between:7305d-1d", 1},
		{"between:7306d-1d", 0},
		{"-between:7306d-1d", 0},
		{"past:1043w", 1},
		{"past:1044w", 0},
	} {
		if n := len(Parse(c.query, grammar).Terms()); n != c.terms {
			t.Errorf("%q: %d terms, want %d", c.query, n, c.terms)
		}
	}

	ago := func(d time.Duration) time.Time { return testNow.Add(-d) }
	pos := Parse("past:7305d", grammar).At(testNow)
	neg := Parse("-past:7305d", grammar).At(testNow)

	for _, r := range []timedRow{
		{name: "created 25y ago", created: ago(25 * 365 * day)},
		{name: "created 25y ago, changed 1d ago", created: ago(25 * 365 * day), modified: ago(day)},
		{name: "created 19y ago", created: ago(19 * 365 * day)},
		{name: "at the bound", created: ago(MaxAge)},
	} {
		if pos.Match(r) == neg.Match(r) {
			t.Errorf("%s: past:7305d = %v, -past:7305d = %v; want exactly one", r.name, pos.Match(r), neg.Match(r))
		}
	}
}

// TestJobHistoryNote: a box that lists jobs says BigQuery keeps about 180
// days of job history once a window reaches further back; at 180 days, or
// in a box without jobs, it says nothing.
func TestJobHistoryNote(t *testing.T) {
	const note = "BigQuery keeps about 180 days of job history"

	jobs := Box{Kinds: Jobs, Noun: "jobs"}
	catalog := Box{Kinds: Catalog, Noun: "the sidebar"}

	for _, c := range []struct {
		query string
		box   Box
		want  bool
	}{
		{"past:181d", jobs, true},
		{"past:180d", jobs, false},
		{"past:25w", jobs, false}, // 175 days
		{"past:26w", jobs, true},  // 182 days
		{"between:200d-190d", jobs, true},
		{"between:180d-10d", jobs, false},
		{"-past:181d", jobs, true}, // only jobs older than 181 days
		{"-past:1d", jobs, false},
		{"-between:400d-300d", jobs, false}, // hides, asks for nothing
		{"orders", jobs, false},
		{"past:181d", catalog, false},
	} {
		got := c.box.Note(Parse(c.query, grammar))
		if strings.Contains(got, note) != c.want {
			t.Errorf("%s box, %q: note %q, want the job history note %v", c.box.Noun, c.query, got, c.want)
		}
	}

	// It sits beside the other notes.
	if got := jobs.Note(Parse("past:181d w:x", grammar)); got != note+"; w: doesn't apply to jobs" {
		t.Errorf("combined note = %q", got)
	}
}
