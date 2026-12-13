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
//	l:team=data          label: key=value, key or =value (Labeled rows)
//	past:10h             created or changed in a window (Timed rows)
//
// Matching ignores case and Unicode accents (diacritics). A qualifier the
// grammar does not declare is bare text, so "a:b" still finds "a:b". A
// qualifier with no value ("tb:") adds no term, so a list keeps every row
// while the query is being typed.
//
// Every box parses with the one grammar (NewGrammar), whose qualifiers come
// from the prefix table, each with the kinds of object it describes. A box
// says which kinds it lists (Box): it ignores the qualifiers that describe
// none of them (Box.Filter) and says so (Box.Note). A surface may take some
// terms out of the input before parsing the rest (Extract), such as the
// commands an empty negated qualifier gives.
//
// Match applies every term to one row. A surface whose containers pass text
// matches down to what they hold, such as a tree, splits a query: Text for
// the terms a container passes on, and InWindow for the windows, which each
// object must pass on its own times. Hides applies the -between: windows to
// objects that are not Rows.
package search

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Schema names the qualifiers a surface accepts and the fields a bare term
// searches. Names are lower case. NewGrammar builds the one grammar every
// box uses. Default need not be a subset of Fields: a surface may search a
// field a bare term can reach but no qualifier names. Aliases maps a
// synonym to the field it stands for ("job" to "j"): Parse writes the
// field's name in Term.Field, so callers match one name only. An alias
// whose field is not in Fields stays bare text, as any undeclared qualifier
// does.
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

// Labeled is a Row with labels, which l: matches. A row that is not Labeled
// has none: a positive l: drops it and a negated one keeps it.
type Labeled interface {
	RowLabels() map[string]string
}

// Timed is a Row with times, which past: and between: match. created or
// modified may be zero. A row that is not Timed, or has neither time, fails
// a positive window.
type Timed interface {
	RowTimes() (created, modified time.Time)
}

// Query is an immutable parsed search.
type Query struct {
	defaults []string
	terms    []Term
	folded   []string // Fold(t.Text) parallel to terms; "" when t.Text is diacritic-only
	ascii    []bool   // folded != "" && IndexNonASCII(folded) < 0 parallel to terms

	// window is the intersection of the positive past: and between: terms
	// and of -past: as an upper bound; hide holds the -between: windows.
	window Window
	hide   []Window
	// recent is the longest -past: span: a row created or changed within
	// it is hidden, so -past:1d shows what past:1d does not.
	recent time.Duration
	// now resolves the windows; zero means time.Now() at each match.
	now time.Time
	// cut reports input past MaxInputBytes, which Parse ignored.
	cut bool
}

// MaxInputBytes bounds the text Parse reads; the rest is ignored and
// Query.Cut reports it. A search box shows that in its note (Box.Note).
const MaxInputBytes = 4 << 10

// Cut reports whether Parse ignored input past MaxInputBytes.
func (q Query) Cut() bool { return q.cut }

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
	rest, cut := capInput(input)
	q.cut = cut
	for {
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		if rest == "" {
			return q
		}
		var t Term
		t, rest = readTerm(rest, s)
		q = q.with(t)
	}
}

// with returns q with t appended, or q itself when t adds nothing: an
// empty value, a malformed or empty-span window (past:abc, between:30d-,
// past:0h), or an l: value with neither key nor value (l:=).
func (q Query) with(t Term) Query {
	if t.Text == "" || t.Field == "l" && emptyLabel(t.Text) {
		return q
	}

	if isWindow(t.Field) {
		w, ok := parseWindow(t.Field, t.Text)

		switch {
		case !ok:
			return q
		case !t.Negated:
			q.window = q.window.intersect(w)
		case t.Field == "past":
			// -past:1d hides what past:1d shows: rows created or changed
			// in the last day. The upper bound is what jobs.list takes;
			// recent hides a row changed since although created before.
			q.window = q.window.intersect(Window{Until: w.Since})
			q.recent = max(q.recent, w.Since)
		default:
			q.hide = append(q.hide, w)
		}
	}

	folded := Fold(t.Text)
	q.terms = append(q.terms, t)
	q.folded = append(q.folded, folded)
	q.ascii = append(q.ascii, folded != "" && IndexNonASCII(folded) < 0)

	return q
}

// Empty reports whether the query has no terms and so matches every row.
func (q Query) Empty() bool { return len(q.terms) == 0 }

// Window returns the positive time window: the intersection of past:,
// between: and -past: (as an upper bound). -between: windows are not in it.
func (q Query) Window() Window { return q.window }

// At returns q with its windows resolved at now.
func (q Query) At(now time.Time) Query {
	q.now = now

	return q
}

// Instant is the time q's windows resolve at (At); zero when q has none
// set, and then each match resolves at the current time.
func (q Query) Instant() time.Time { return q.now }

// Keep returns q with only the terms keep accepts, its windows recomputed
// from them.
func (q Query) Keep(keep func(Term) bool) Query {
	out := Query{defaults: q.defaults, now: q.now, cut: q.cut}
	for _, t := range q.terms {
		if keep(t) {
			out = out.with(t)
		}
	}

	return out
}

// Text returns q without its past: and between: terms: the text and label
// terms only, with no windows. Its instant is kept.
func (q Query) Text() Query {
	return q.Keep(func(t Term) bool { return !isWindow(t.Field) })
}

// InWindow reports whether row passes q's windows alone: its created or
// modified time is in the positive window (a row that is not Timed fails
// one), and no -between: window holds its primary time. A query without
// windows keeps every row. q.Text().Match(row) && q.InWindow(row) is
// q.Match(row); a surface that applies text to a subtree and windows to
// each object splits a query this way.
func (q Query) InWindow(row Row) bool {
	if q.window.IsZero() && !hasHide(&q) {
		return true
	}

	now := resolveNow(&q)

	t, ok := row.(Timed)
	if !ok {
		return q.window.IsZero()
	}

	created, modified := t.RowTimes()

	return q.window.containsEither(created, modified, now) && !hidesAt(&q, created, modified, now)
}

// KeepsUnmatched reports whether rows that never match a term themselves
// (placeholders such as "Loading…" or "No tables", notes) pass q's windows
// under a container that shows: always without a positive window, and with
// one only when q also has a positive bare term, which is what makes a
// container show its subtree. A window no time fits keeps none. Without
// this, a window alone would show every empty or failed container.
func (q Query) KeepsUnmatched() bool {
	if q.window.Empty() {
		return false
	}

	if q.window.IsZero() {
		return true
	}

	for _, t := range q.terms {
		if t.Field == "" && !t.Negated {
			return true
		}
	}

	return false
}

// Hides reports whether a -between: window of q holds the primary time,
// created or else modified, of an object with these times, or whether a
// -past: span holds either time. An object with neither time is never
// hidden. It serves objects that are not Rows, such as catalog search hits.
func (q Query) Hides(created, modified time.Time) bool {
	if !hasHide(&q) {
		return false
	}

	return hidesAt(&q, created, modified, resolveNow(&q))
}

// hasHide reports whether q has a -between: window or a -past: span.
func hasHide(q *Query) bool { return len(q.hide) > 0 || q.recent > 0 }

func hidesAt(q *Query, created, modified, now time.Time) bool {
	if q.recent > 0 {
		if w := (Window{Since: q.recent}); !created.IsZero() && w.contains(created, now) || !modified.IsZero() && w.contains(modified, now) {
			return true
		}
	}

	primary := created
	if primary.IsZero() {
		primary = modified
	}

	for _, w := range q.hide {
		if w.hides(primary, now) {
			return true
		}
	}

	return false
}

// Match reports whether row satisfies every term of q.
func (q Query) Match(row Row) bool {
	now := resolveNow(&q)

	return includes(&q, row, now) && !excludes(&q, row, now)
}

// Includes reports whether row hits every positive term of q and, when q
// has a positive window, whether row's created or modified time is in it.
// A query with no positive term includes every row.
func (q Query) Includes(row Row) bool { return includes(&q, row, resolveNow(&q)) }

// Excludes reports whether row hits a negated term of q, or whether its
// primary time (created, else modified) is in a -between: window.
func (q Query) Excludes(row Row) bool { return excludes(&q, row, resolveNow(&q)) }

// resolveNow returns the instant the windows resolve at: q's own, or the
// current time when q has windows and no instant.
func resolveNow(q *Query) time.Time {
	if q.now.IsZero() && (!q.window.IsZero() || hasHide(q)) {
		return time.Now()
	}

	return q.now
}

func includes(q *Query, row Row, now time.Time) bool {
	if !q.window.IsZero() {
		t, ok := row.(Timed)
		if !ok {
			return false
		}

		created, modified := t.RowTimes()
		if !q.window.containsEither(created, modified, now) {
			return false
		}
	}

	for i, t := range q.terms {
		if !t.Negated && !isWindow(t.Field) && !termHit(q, row, i, t) {
			return false
		}
	}

	return true
}

func excludes(q *Query, row Row, now time.Time) bool {
	if hasHide(q) {
		if t, ok := row.(Timed); ok {
			created, modified := t.RowTimes()
			if hidesAt(q, created, modified, now) {
				return true
			}
		}
	}

	for i, t := range q.terms {
		if t.Negated && !isWindow(t.Field) && termHit(q, row, i, t) {
			return true
		}
	}

	return false
}

func termHit(q *Query, row Row, i int, t Term) bool {
	folded, foldedASCII := q.folded[i], q.ascii[i]
	if t.Field == "l" {
		l, ok := row.(Labeled)

		return ok && LabelHit(l.RowLabels(), t.Text)
	}

	if t.Field != "" {
		return containsTerm(row, t.Field, t.Text, folded, foldedASCII)
	}
	for _, f := range q.defaults {
		if containsTerm(row, f, t.Text, folded, foldedASCII) {
			return true
		}
	}
	return false
}

func containsTerm(row Row, field, raw, folded string, foldedASCII bool) bool {
	text, ok := row.Field(field)
	if !ok || text == "" {
		return false
	}
	return containsFoldPrecomputed(text, raw, folded, foldedASCII)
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

	// A qualifier's name ends at a colon in the first word: looking past
	// the word would rescan the rest of the input for every term.
	if i := strings.IndexByte(s[:wordEnd(s)], ':'); i >= 0 {
		name, after := s[:i], s[i+1:]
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
	i := wordEnd(s)
	return s[:i], s[i:]
}

// wordEnd is the index of the first space in s, or len(s). Every scan of
// the input for a term's end or its colon reads at most the bytes up to it.
func wordEnd(s string) int {
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		i = len(s)
	}
	if scanned != nil {
		scanned(i)
	}
	return i
}

// scanned, when set (tests), counts the bytes each word scan reads.
var scanned func(n int)

// capInput returns input cut to MaxInputBytes on a rune boundary, and
// whether anything but space was cut.
func capInput(input string) (string, bool) {
	if len(input) <= MaxInputBytes {
		return input, false
	}

	n := MaxInputBytes
	for n > 0 && !utf8.RuneStart(input[n]) {
		n--
	}

	return input[:n], strings.TrimSpace(input[n:]) != ""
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
	// Only the text Parse reads is searched for terms; the rest is kept
	// as typed for Parse to ignore.
	head, _ := capInput(input)
	tail := input[len(head):]

	var b strings.Builder
	cur := head
	for {
		trimmed := strings.TrimLeftFunc(cur, unicode.IsSpace)
		b.WriteString(cur[:len(cur)-len(trimmed)])
		if trimmed == "" {
			if len(taken) == 0 {
				return input, nil
			}
			b.WriteString(tail)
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
