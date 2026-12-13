package search

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// Box is a search box: the kinds of object it lists, the qualifiers it
// skips although they describe one of those kinds (the sidebar never reads
// SQL, so it skips q:), and the noun its notes name it by ("jobs").
type Box struct {
	Kinds Kind
	Skip  []string
	Noun  string
}

// Applies reports whether b applies qualifier field: it describes a kind b
// lists and b does not skip it. Bare terms always apply.
func (b Box) Applies(field string) bool {
	return Applies(field)&b.Kinds != 0 && !slices.Contains(b.Skip, field)
}

// Filter returns q without the terms b does not apply, so the rest of the
// search still runs.
func (b Box) Filter(q Query) Query {
	return q.Keep(func(t Term) bool { return b.Applies(t.Field) })
}

// Note is the line b shows under its search field for q, the query as
// typed: the text past MaxInputBytes, which Parse ignored; for a box that
// lists jobs, a window reaching back past JobHistoryDays, which BigQuery
// does not keep; and the qualifiers b ignores ("w: doesn't apply to
// jobs"). It is "" when there is nothing to say.
func (b Box) Note(q Query) string {
	var notes []string

	if q.Cut() {
		notes = append(notes, "Text past "+strconv.Itoa(MaxInputBytes>>10)+" KB is ignored")
	}

	if b.Kinds&Jobs != 0 && q.window.reachesBefore(JobHistoryDays*24*time.Hour) {
		notes = append(notes, "BigQuery keeps about "+strconv.Itoa(JobHistoryDays)+" days of job history")
	}

	if note := b.skippedNote(q); note != "" {
		notes = append(notes, note)
	}

	return strings.Join(notes, "; ")
}

func (b Box) skippedNote(q Query) string {
	var skipped []string

	for _, t := range q.terms {
		if t.Field == "" || b.Applies(t.Field) {
			continue
		}

		if name := t.Field + ":"; !slices.Contains(skipped, name) {
			skipped = append(skipped, name)
		}
	}

	switch n := len(skipped); n {
	case 0:
		return ""
	case 1:
		return skipped[0] + " doesn't apply to " + b.Noun
	default:
		return strings.Join(skipped[:n-1], ", ") + " and " + skipped[n-1] + " don't apply to " + b.Noun
	}
}
