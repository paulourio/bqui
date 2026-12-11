package search

import (
	"slices"
	"strings"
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
// typed: the qualifiers it ignores ("w: doesn't apply to jobs"), and while
// a window is on in a box that lists the catalog, that windows don't search
// it yet. It is "" when there is nothing to say.
func (b Box) Note(q Query) string {
	var skipped []string

	for _, t := range q.terms {
		if t.Field == "" || b.Applies(t.Field) {
			continue
		}

		if name := t.Field + ":"; !slices.Contains(skipped, name) {
			skipped = append(skipped, name)
		}
	}

	var parts []string

	switch n := len(skipped); n {
	case 0:
	case 1:
		parts = append(parts, skipped[0]+" doesn't apply to "+b.Noun)
	default:
		list := strings.Join(skipped[:n-1], ", ") + " and " + skipped[n-1]
		parts = append(parts, list+" don't apply to "+b.Noun)
	}

	// phase 2: drop once catalog results carry times.
	if b.Applies("past") && b.Kinds&Catalog != 0 && !q.window.IsZero() {
		parts = append(parts, CatalogWindowNote)
	}

	return strings.Join(parts, " · ")
}
