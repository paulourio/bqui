package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/search"
)

// jobGrammar is the job lists' grammar (docs/search-grammar.md, section
// 2.1): j: (job:) the job ID, u: (user:) the user, p: the project, q: the
// SQL, l: (label:) the labels, state:, type: and error:, and the time
// windows past: and between:. A bare term searches the ID, user, state,
// type, error and SQL.
var jobGrammar = search.NewSchema(
	[]string{"j", "u", "state", "type", "error", "q"},
	"j", "u", "p", "state", "type", "error", "q", "l", "past", "between",
)

// JobGrammar returns the job lists' grammar (help text, tests).
func JobGrammar() search.Schema { return jobGrammar }

// JobSearchHelp is the job search field's help, generated from the grammar.
func JobSearchHelp() string { return search.Help(jobGrammar) }

// Field implements search.Row for the job lists.
func (r JobRow) Field(name string) (string, bool) {
	switch name {
	case "j":
		return r.Ref.JobID, true
	case "u":
		return r.User, true
	case "p":
		return r.Ref.Project, true
	case "state":
		return r.State, true
	case "type":
		return r.Type, true
	case "error":
		return r.Error, true
	case "q":
		return r.SQL, true
	}

	return "", false
}

// MaxJobAge bounds a time window's offsets: a longer one is cut to it.
// BigQuery keeps about six months of job history, so the cut drops no job
// jobs.list could return.
const MaxJobAge = 400 * 24 * time.Hour

// JobWindow is a creation-time window relative to now: jobs created after
// now-Since (no lower bound when Since is 0) and up to now-Until (no upper
// bound when Until is 0). past:10h is {Since: 10h}; between:30d-15d is
// {Since: 30d, Until: 15d}.
type JobWindow struct {
	Since, Until time.Duration
}

// IsZero reports whether w constrains nothing.
func (w JobWindow) IsZero() bool { return w == JobWindow{} }

// Empty reports whether no time fits w, as past:1d between:30d-15d.
func (w JobWindow) Empty() bool { return w.Since > 0 && w.Since <= w.Until }

// Bounds resolves w at now: the earliest and latest creation times, each
// zero when unbounded. They are what jobs.list gets as minCreationTime and
// maxCreationTime.
func (w JobWindow) Bounds(now time.Time) (minTime, maxTime time.Time) {
	if w.Since > 0 {
		minTime = now.Add(-w.Since)
	}

	if w.Until > 0 {
		maxTime = now.Add(-w.Until)
	}

	return minTime, maxTime
}

// contains reports whether created falls in w resolved at now. A window
// keeps no job without a creation time.
func (w JobWindow) contains(created, now time.Time) bool {
	if w.IsZero() {
		return true
	}

	if created.IsZero() || w.Empty() {
		return false
	}

	lo, hi := w.Bounds(now)

	return (lo.IsZero() || !created.Before(lo)) && (hi.IsZero() || !created.After(hi))
}

// intersect narrows w by v: both must hold.
func (w JobWindow) intersect(v JobWindow) JobWindow {
	if v.Since > 0 && (w.Since == 0 || v.Since < w.Since) {
		w.Since = v.Since
	}

	w.Until = max(w.Until, v.Until)

	return w
}

// parseAge reads an age such as 10h or 30d (units m, h, d, w), cut to
// MaxJobAge. ok is false for anything else, so a value being typed adds no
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

	if time.Duration(n) > MaxJobAge/unit {
		return MaxJobAge, true
	}

	return time.Duration(n) * unit, true
}

// parseWindow reads a past: or between: value; ok is false when it is
// malformed or selects no span (past:0h).
func parseWindow(field, value string) (JobWindow, bool) {
	switch field {
	case "past":
		d, ok := parseAge(value)
		return JobWindow{Since: d}, ok && d > 0
	case "between":
		a, b, found := strings.Cut(value, "-")
		if !found {
			return JobWindow{}, false
		}

		da, okA := parseAge(a)
		db, okB := parseAge(b)
		w := JobWindow{Since: max(da, db), Until: min(da, db)}

		return w, okA && okB && w.Since > 0
	}

	return JobWindow{}, false
}

// JobQuery is a parsed job-list search: text terms, label terms and time
// windows.
type JobQuery struct {
	text   search.Query
	labels []search.Term
	window JobWindow   // past:, between: and -past:, sent to jobs.list
	hide   []JobWindow // -between: windows, applied to loaded rows only
}

// ParseJobQuery reads a job-list search (see jobGrammar). Malformed windows
// and label terms with neither key nor value add nothing.
func ParseJobQuery(input string) JobQuery {
	rest, taken := search.Extract(input, jobGrammar, func(t search.Term) bool {
		return t.Field == "l" || t.Field == "past" || t.Field == "between"
	})

	q := JobQuery{text: search.Parse(rest, jobGrammar)}

	for _, t := range taken {
		if t.Field == "l" {
			if key, value, _ := strings.Cut(t.Text, "="); key != "" || value != "" {
				q.labels = append(q.labels, t)
			}

			continue
		}

		w, ok := parseWindow(t.Field, t.Text)

		switch {
		case !ok:
		case !t.Negated:
			q.window = q.window.intersect(w)
		case w.Until == 0:
			// -past:1d hides the last day: an upper bound jobs.list takes.
			q.window = q.window.intersect(JobWindow{Until: w.Since})
		default:
			q.hide = append(q.hide, w)
		}
	}

	return q
}

// Window returns the creation-time window jobs.list should get.
func (q JobQuery) Window() JobWindow { return q.window }

// Empty reports whether q keeps every row.
func (q JobQuery) Empty() bool {
	return q.text.Empty() && len(q.labels) == 0 && q.window.IsZero() && len(q.hide) == 0
}

// Match reports whether r satisfies q with windows resolved at now.
func (q JobQuery) Match(r *JobRow, now time.Time) bool {
	if !q.window.contains(r.Created, now) {
		return false
	}

	for _, w := range q.hide {
		if !r.Created.IsZero() && w.contains(r.Created, now) {
			return false
		}
	}

	for _, t := range q.labels {
		if labelHit(r.Labels, t.Text) == t.Negated {
			return false
		}
	}

	return q.text.Match(r)
}

// Filter keeps the rows matching q at now, or rows itself when q is empty.
func (q JobQuery) Filter(rows []JobRow, now time.Time) []JobRow {
	if q.Empty() {
		return rows
	}

	var out []JobRow

	for i := range rows {
		if q.Match(&rows[i], now) {
			out = append(out, rows[i])
		}
	}

	return out
}

// labelHit reports whether a label matches the l: value "key=value", "key"
// or "=value": the key contains key and the value contains value, ignoring
// case and accents.
func labelHit(labels map[string]string, term string) bool {
	key, value, _ := strings.Cut(term, "=")

	for k, v := range labels {
		if search.ContainsFold(k, key) && search.ContainsFold(v, value) {
			return true
		}
	}

	return false
}

// FilterJobRows keeps the rows that match q under the job grammar (see
// jobGrammar), with time windows resolved now: every term must match, so
// "word shakes" keeps the rows whose SQL, job ID or user contain both
// words.
func FilterJobRows(rows []JobRow, q string) []JobRow {
	return ParseJobQuery(q).Filter(rows, time.Now())
}
