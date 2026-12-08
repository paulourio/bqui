// Package search parses the search-box grammar shared by the explorer tree,
// the job lists and Search Everywhere, and matches parsed queries against rows.
//
// A query is whitespace-separated terms that must all match:
//
//	orders               bare term: substring of any default field
//	"daily orders"       phrase: the text with its spaces
//	-staging             negated: rows containing it are dropped
//	tb:daily             qualified: substring of one named field
//	ds:sales tb:daily    several qualifiers must all match
//	job:bhv -error       a qualified term can be negated too
//
// Matching ignores case. A qualifier the surface does not declare is bare
// text, so "a:b" still finds "a:b". A qualifier with no value ("tb:") adds
// no term, so a list keeps every row while the query is being typed.
package search

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Schema names the qualifiers a surface accepts and the fields a bare term
// searches. Names are lower case. Default need not be a subset of Fields: a
// surface may search a field a bare term can reach but no qualifier names.
type Schema struct {
	Fields  []string
	Default []string
}

// Row exposes the searchable text of a named field. ok is false when the row
// has no such field, and then no term on that field matches it.
type Row interface {
	Field(name string) (text string, ok bool)
}

// Query is an immutable parsed search.
type Query struct {
	defaults []string
	terms    []Term
}

// Term is one parsed clause of a Query.
type Term struct {
	Field   string // lower-case qualifier; empty for a bare term
	Text    string // lower-case needle
	Negated bool
}

// Terms returns a copy of the parsed terms in input order.
func (q Query) Terms() []Term { return slices.Clone(q.terms) }

// Parse reads input under schema s. Parsing never fails: malformed input
// (an unclosed quote, a stray colon) is read as text, so a query being typed
// always yields a usable result.
func Parse(input string, s Schema) Query {
	q := Query{defaults: append([]string(nil), s.Default...)}
	rest := input
	for {
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		if rest == "" {
			return q
		}
		var t Term
		t, rest = readTerm(rest, s.Fields)
		if t.Text != "" {
			q.terms = append(q.terms, t)
		}
	}
}

// Empty reports whether the query has no terms and so matches every row.
func (q Query) Empty() bool { return len(q.terms) == 0 }

// Term is one parsed term of a query, for callers that send the terms to
// another search.
type Term struct {
	Field   string // lower-case qualifier; empty for a bare term
	Text    string // lower-case needle
	Negated bool
}

// Terms returns the terms of q in input order.
func (q Query) Terms() []Term {
	out := make([]Term, len(q.terms))
	for i, t := range q.terms {
		out[i] = Term{Field: t.field, Text: t.text, Negated: t.negated}
	}

	return out
}

// Match reports whether row satisfies every term of q.
func (q Query) Match(row Row) bool {
	return q.Includes(row) && !q.Excludes(row)
}

// Includes reports whether row hits every positive term of q. A query with no
// positive term includes every row.
func (q Query) Includes(row Row) bool {
	for _, t := range q.terms {
		if !t.Negated && !t.hit(row, q.defaults) {
			return false
		}
	}
	return true
}

// Excludes reports whether row hits a negated term of q.
func (q Query) Excludes(row Row) bool {
	for _, t := range q.terms {
		if t.Negated && t.hit(row, q.defaults) {
			return true
		}
	}
	return false
}

func (t Term) hit(row Row, defaults []string) bool {
	if t.Field != "" {
		return contains(row, t.Field, t.Text)
	}
	for _, f := range defaults {
		if contains(row, f, t.Text) {
			return true
		}
	}
	return false
}

func contains(row Row, field, needle string) bool {
	text, ok := row.Field(field)
	return ok && strings.Contains(strings.ToLower(text), needle)
}

// readTerm reads one term from the start of s, which has no leading space,
// and returns the unread rest. It always consumes at least one byte. A term
// that adds nothing (an empty qualifier value, an empty phrase) has empty text.
func readTerm(s string, fields []string) (Term, string) {
	var negated bool
	if len(s) > 1 && s[0] == '-' && !startsWithSpace(s[1:]) {
		negated = true
		s = s[1:]
	}

	if s[0] == '"' {
		text, rest := readPhrase(s)
		return Term{Text: strings.ToLower(text), Negated: negated}, rest
	}

	if name, after, ok := strings.Cut(s, ":"); ok {
		if field, known := lookup(fields, name); known {
			var text, rest string
			if after != "" && after[0] == '"' {
				text, rest = readPhrase(after)
			} else {
				text, rest = splitWord(after)
			}
			return Term{Field: field, Text: strings.ToLower(text), Negated: negated}, rest
		}
	}

	word, rest := splitWord(s)
	return Term{Text: strings.ToLower(word), Negated: negated}, rest
}

// readPhrase reads a double-quoted phrase at the start of s. An unclosed
// quote runs to the end of the input.
func readPhrase(s string) (text, rest string) {
	text, rest, closed := strings.Cut(s[1:], `"`)
	if !closed {
		return text, ""
	}
	return text, rest
}

// splitWord reads a bare word up to the next space.
func splitWord(s string) (word, rest string) {
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i:]
}

func startsWithSpace(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsSpace(r)
}

func lookup(fields []string, name string) (string, bool) {
	name = strings.ToLower(name)
	for _, f := range fields {
		if f == name {
			return f, true
		}
	}
	return "", false
}
