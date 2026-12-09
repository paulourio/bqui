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
// Matching ignores case and Unicode accents (diacritics). A qualifier the
// surface does not declare is bare text, so "a:b" still finds "a:b". A
// qualifier with no value ("tb:") adds no term, so a list keeps every row
// while the query is being typed. A surface may declare synonyms of its
// qualifiers (Schema.Aliases), and may take some terms out of the input
// before parsing the rest (Extract), such as time windows it applies itself.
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
// Aliases maps a synonym to the field it stands for ("job" to "j"): Parse
// writes the field's name in Term.Field, so callers match one name only. An
// alias whose field is not in Fields stays bare text, as any undeclared
// qualifier does.
type Schema struct {
	Fields  []string
	Aliases map[string]string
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
	folded   []string // Fold(t.Text) parallel to terms; "" when t.Text is diacritic-only
	ascii    []bool   // IndexNonASCII(t.Text) < 0 parallel to terms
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
		t, rest = readTerm(rest, s)
		if t.Text != "" {
			q.terms = append(q.terms, t)
			q.folded = append(q.folded, Fold(t.Text))
			q.ascii = append(q.ascii, IndexNonASCII(t.Text) < 0)
		}
	}
}

// Empty reports whether the query has no terms and so matches every row.
func (q Query) Empty() bool { return len(q.terms) == 0 }

// Match reports whether row satisfies every term of q.
func (q Query) Match(row Row) bool {
	return q.Includes(row) && !q.Excludes(row)
}

// Includes reports whether row hits every positive term of q. A query with no
// positive term includes every row.
func (q Query) Includes(row Row) bool {
	for i, t := range q.terms {
		if !t.Negated && !q.termHit(row, i, t) {
			return false
		}
	}
	return true
}

// Excludes reports whether row hits a negated term of q.
func (q Query) Excludes(row Row) bool {
	for i, t := range q.terms {
		if t.Negated && q.termHit(row, i, t) {
			return true
		}
	}
	return false
}

func (q Query) termHit(row Row, i int, t Term) bool {
	folded, isASCII := q.folded[i], q.ascii[i]
	if t.Field != "" {
		return containsTerm(row, t.Field, t.Text, folded, isASCII)
	}
	for _, f := range q.defaults {
		if containsTerm(row, f, t.Text, folded, isASCII) {
			return true
		}
	}
	return false
}

func containsTerm(row Row, field, raw, folded string, rawASCII bool) bool {
	text, ok := row.Field(field)
	if !ok || text == "" {
		return false
	}
	if rawASCII && IndexNonASCII(text) < 0 {
		return containsFoldASCII(text, raw)
	}
	if folded == "" {
		return containsFoldRaw(text, raw)
	}
	return strings.Contains(Fold(text), folded)
}

// readTerm reads one term from the start of s, which has no leading space,
// and returns the unread rest. It always consumes at least one byte. A term
// that adds nothing (an empty qualifier value, an empty phrase) has empty text.
func readTerm(s string, schema Schema) (Term, string) {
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
		if field, known := lookup(schema, name); known {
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

func lookup(s Schema, name string) (string, bool) {
	name = strings.ToLower(name)
	if field, ok := s.Aliases[name]; ok {
		name = field
	}
	for _, f := range s.Fields {
		if f == name {
			return f, true
		}
	}
	return "", false
}

// Extract removes from input the terms take accepts and returns the rest of
// the input, with its other terms as typed (case, quotes and spacing kept),
// and the removed terms in input order. take also sees terms with an empty
// value ("-j:", "past:"), which Parse drops: a surface reads them as
// commands, such as excluding a kind of result. Parse(rest, s) yields the
// terms take did not accept.
func Extract(input string, s Schema, take func(Term) bool) (rest string, taken []Term) {
	var b strings.Builder
	cur := input
	for {
		trimmed := strings.TrimLeftFunc(cur, unicode.IsSpace)
		b.WriteString(cur[:len(cur)-len(trimmed)])
		if trimmed == "" {
			if len(taken) == 0 {
				return input, nil
			}
			return b.String(), taken
		}
		t, after := readTerm(trimmed, s)
		if take(t) {
			taken = append(taken, t)
			// A space keeps the neighbors apart, so a phrase before the
			// removed term never runs into the term after it.
			b.WriteByte(' ')
		} else {
			b.WriteString(trimmed[:len(trimmed)-len(after)])
		}
		cur = after
	}
}
