package app

import (
	"time"

	"github.com/paulourio/bqui/internal/search"
)

// jobGrammar is the one search grammar (docs/search-grammar.md, section
// 2.1) as the job lists read it: a bare term searches the ID, user, state,
// type, error and SQL.
var jobGrammar = search.NewGrammar("j", "u", "state", "type", "error", "q")

// JobBox is the job lists' search box: it lists jobs, so qualifiers that
// describe only other kinds (ds:, tb:, w:) are ignored with a note.
var JobBox = search.Box{Kinds: search.Jobs, Noun: "jobs"}

// JobSearchHelp is the job search field's help, generated from the prefix
// table.
func JobSearchHelp() string { return search.Help(JobBox) }

// Field implements search.Row for the job lists.
func (r JobRow) Field(name string) (string, bool) {
	switch name {
	case "j":
		return r.Ref.JobID, true
	case "u":
		if r.Account != "" {
			return r.User + " " + r.Account, true
		}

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

// RowLabels implements search.Labeled: the job's labels.
func (r JobRow) RowLabels() map[string]string { return r.Labels }

// RowTimes implements search.Timed: a job is created, and changes when it
// ends.
func (r JobRow) RowTimes() (created, modified time.Time) { return r.Created, r.Ended }

// JobWindow is a time window relative to now (search.Window). For jobs.list
// it bounds the creation time.
type JobWindow = search.Window

// JobQuery is a parsed job-list search.
type JobQuery struct {
	q    search.Query
	note string
}

// ParseJobQuery reads a job-list search under the one grammar. Qualifiers
// that describe no job are left out and named by Note.
func ParseJobQuery(input string) JobQuery {
	q := search.Parse(input, jobGrammar)

	return JobQuery{q: JobBox.Filter(q), note: JobBox.Note(q)}
}

// Window returns the creation-time window jobs.list should get.
func (q JobQuery) Window() JobWindow { return q.q.Window() }

// jobStateCandidates pairs each app-level JobRow.State with the BigQuery
// jobs.list stateFilter value that can return it (failed jobs have BigQuery
// state DONE with errorResult set).
var jobStateCandidates = [...]struct {
	appState string
	bqState  string
}{
	{"pending", "pending"},
	{"running", "running"},
	{"done", "done"},
	{"error", "done"},
}

func stateTermsMatch(appState string, terms []search.Term) bool {
	for _, t := range terms {
		if search.ContainsFold(appState, t.Text) == t.Negated {
			return false
		}
	}

	return true
}

// StateFilter returns the BigQuery jobs.list stateFilter values ("pending",
// "running", "done") that can satisfy q's state: and error: terms, and whether
// no job state can match (impossible). A nil states slice with impossible=false
// means all states may match and stateFilter should be omitted.
func (q JobQuery) StateFilter() (states []string, impossible bool) {
	var (
		stateTerms       []search.Term
		hasPositiveError bool
	)

	for _, t := range q.q.Terms() {
		switch {
		case t.Field == "state":
			stateTerms = append(stateTerms, t)
		case t.Field == "error" && !t.Negated:
			hasPositiveError = true
		}
	}

	if len(stateTerms) == 0 && !hasPositiveError {
		return nil, false
	}

	allow := map[string]bool{}
	for _, c := range jobStateCandidates {
		if hasPositiveError && c.appState != "error" {
			continue
		}

		if stateTermsMatch(c.appState, stateTerms) {
			allow[c.bqState] = true
		}
	}

	for _, s := range [...]string{"pending", "running", "done"} {
		if allow[s] {
			states = append(states, s)
		}
	}

	switch len(states) {
	case 0:
		return nil, true
	case 3:
		return nil, false
	default:
		return states, false
	}
}

// HasUserFilter reports whether q includes a positive u:/user: qualifier.
func (q JobQuery) HasUserFilter() bool {
	for _, t := range q.q.Terms() {
		if t.Field == "u" && !t.Negated {
			return true
		}
	}

	return false
}

// HasClientFilter reports whether q constrains fields beyond positive creation
// time windows, so jobs.list may return rows that q filters out client-side.
func (q JobQuery) HasClientFilter() bool {
	for _, t := range q.q.Terms() {
		if t.Negated || (t.Field != "past" && t.Field != "between") {
			return true
		}
	}

	return false
}

// Empty reports whether q keeps every row.
func (q JobQuery) Empty() bool { return q.q.Empty() }

// Note is the line under the search field: the typed qualifiers that do not
// apply to jobs, or "".
func (q JobQuery) Note() string { return q.note }

// Qualifiers returns q without its bare terms, for a list that ranks bare
// words itself (Telescope).
func (q JobQuery) Qualifiers() JobQuery {
	q.q = q.q.Keep(func(t search.Term) bool { return t.Field != "" })

	return q
}

// Without returns q without its terms on field, for a list that applies
// that qualifier itself (Telescope's q:).
func (q JobQuery) Without(field string) JobQuery {
	q.q = q.q.Keep(func(t search.Term) bool { return t.Field != field })

	return q
}

// Match reports whether r satisfies q with windows resolved at now.
func (q JobQuery) Match(r *JobRow, now time.Time) bool { return q.q.At(now).Match(r) }

// Filter keeps the rows matching q at now, or rows itself when q is empty.
func (q JobQuery) Filter(rows []JobRow, now time.Time) []JobRow {
	if q.Empty() {
		return rows
	}

	at := q.q.At(now)

	var out []JobRow

	for i := range rows {
		if at.Match(&rows[i]) {
			out = append(out, rows[i])
		}
	}

	return out
}

// FilterJobRows keeps the rows that match q under the job grammar, with
// time windows resolved now: every term must match, so "word shakes" keeps
// the rows whose SQL, job ID or user contain both words.
func FilterJobRows(rows []JobRow, q string) []JobRow {
	return ParseJobQuery(q).Filter(rows, time.Now())
}
