package compose

import (
	"fmt"
	"strings"
)

// Scope is the part of the query an answer replaces, named by its tag.
type Scope int

// Scopes, in the order of the reply contract (docs/compose.md).
const (
	ScopeNone Scope = iota
	ScopeInsert
	ScopeSelection
	ScopeStatement
	ScopeDocument
	ScopeAnswer
)

var scopeTags = [...]string{
	ScopeInsert:    "insert_at_cursor",
	ScopeSelection: "replace_selection",
	ScopeStatement: "replace_statement",
	ScopeDocument:  "replace_document",
	ScopeAnswer:    "answer",
}

// Tag returns the scope's tag name, such as "replace_statement".
func (s Scope) Tag() string {
	if s <= ScopeNone || int(s) >= len(scopeTags) {
		return ""
	}

	return scopeTags[s]
}

// Label is the box's word for the scope while the answer streams and in
// the review, such as "Replacing statement".
func (s Scope) Label() string {
	switch s {
	case ScopeInsert:
		return "Inserting at cursor"
	case ScopeSelection:
		return "Replacing selection"
	case ScopeStatement:
		return "Replacing statement"
	case ScopeDocument:
		return "Replacing query"
	case ScopeAnswer:
		return "Answering"
	default:
		return ""
	}
}

// Scopes is a set of scopes.
type Scopes uint8

// Has reports whether s is in the set.
func (ss Scopes) Has(s Scope) bool { return s > ScopeNone && ss&(1<<s) != 0 }

func (ss Scopes) with(s Scope) Scopes { return ss | 1<<s }

// Tags lists the set's tag names in contract order.
func (ss Scopes) Tags() []string {
	var out []string

	for s := ScopeInsert; s <= ScopeAnswer; s++ {
		if ss.Has(s) {
			out = append(out, s.Tag())
		}
	}

	return out
}

// MaxSummaryRunes caps the summary line shown above the diff.
const MaxSummaryRunes = 300

// Reply is a parsed agent answer.
type Reply struct {
	Scope Scope
	// Body is the tag's content: SQL for an edit, text for an answer. A
	// single surrounding Markdown fence and stray prompt markers are
	// removed.
	Body string
	// Summary is the optional one-line <summary>, whitespace collapsed.
	Summary string
}

// ReplyError is a reply that cannot be applied. Its text is what the box
// shows.
type ReplyError string

func (e ReplyError) Error() string { return string(e) }

// Reply failures.
const (
	ErrNoEdit       ReplyError = "The agent's reply had no edit"
	ErrManyEdits    ReplyError = "The agent's reply had more than one edit"
	ErrUnterminated ReplyError = "The agent's reply ended inside its edit"
	ErrScope        ReplyError = "The agent's reply used a scope it was not offered"
)

// ParseReply extracts the one scope tag of a complete reply. Text outside
// the tags is ignored. The scope must be in allowed.
func ParseReply(text string, allowed Scopes) (Reply, error) {
	scope, open, err := findEdit(text)
	if err != nil {
		return Reply{}, err
	}

	closeTag := "</" + scope.Tag() + ">"
	start := open + len(scope.Tag()) + 2

	end := strings.Index(text[start:], closeTag)
	if end < 0 {
		return Reply{}, ErrUnterminated
	}

	if !allowed.Has(scope) {
		return Reply{}, fmt.Errorf("%w: <%s>", ErrScope, scope.Tag())
	}

	return Reply{
		Scope:   scope,
		Body:    cleanBody(text[start : start+end]),
		Summary: summary(text[:open]),
	}, nil
}

// findEdit returns the scope and byte offset of the only opening edit tag.
func findEdit(text string) (Scope, int, error) {
	scope, at := ScopeNone, -1

	for s := ScopeInsert; s <= ScopeAnswer; s++ {
		tag := "<" + s.Tag() + ">"

		i := strings.Index(text, tag)
		if i < 0 {
			continue
		}

		if at >= 0 || strings.Contains(text[i+len(tag):], tag) {
			return ScopeNone, 0, ErrManyEdits
		}

		scope, at = s, i
	}

	if at < 0 {
		return ScopeNone, 0, ErrNoEdit
	}

	return scope, at, nil
}

// markers are the prompt's position markers; a model sometimes copies
// them into its answer.
var markers = strings.NewReplacer(
	markStmt, "", markStmtEnd, "", markSel, "", markSelEnd, "", markCursor, "",
)

func cleanBody(s string) string {
	s = markers.Replace(s)
	s = strings.TrimPrefix(s, "\n")
	s = strings.TrimSuffix(s, "\n")

	t := strings.TrimSpace(s)
	if strings.HasPrefix(t, "```") && strings.HasSuffix(t, "```") && len(t) > 6 {
		if nl := strings.IndexByte(t, '\n'); nl >= 0 && nl < len(t)-3 {
			return strings.TrimSuffix(t[nl+1:len(t)-3], "\n")
		}
	}

	return s
}

func summary(before string) string {
	_, rest, ok := strings.Cut(before, "<summary>")
	if !ok {
		return ""
	}

	body, _, ok := strings.Cut(rest, "</summary>")
	if !ok {
		return ""
	}

	return cutRunes(strings.Join(strings.Fields(body), " "), MaxSummaryRunes)
}

// Stream follows a reply while it arrives, so the box can name the scope
// as soon as the opening tag shows and count the body's bytes. It looks
// only at new text, so a long reply costs linear time.
type Stream struct {
	buf   strings.Builder
	seen  int // bytes already searched for a tag
	scope Scope
	body  int // offset of the body, once the tag is seen
}

// maxTagLen is the longest opening tag, the overlap kept between searches.
const maxTagLen = len("<insert_at_cursor>")

// Write appends a chunk.
func (st *Stream) Write(chunk string) {
	st.buf.WriteString(chunk)

	if st.scope != ScopeNone {
		return
	}

	text := st.buf.String()
	from := max(0, st.seen-maxTagLen)
	best, at := ScopeNone, -1

	for s := ScopeInsert; s <= ScopeAnswer; s++ {
		tag := "<" + s.Tag() + ">"
		if i := strings.Index(text[from:], tag); i >= 0 && (at < 0 || from+i < at) {
			best, at = s, from+i
		}
	}

	st.seen = len(text)

	if at >= 0 {
		st.scope = best
		st.body = at + len(best.Tag()) + 2
	}
}

// Scope is the scope of the first opening tag seen, or ScopeNone.
func (st *Stream) Scope() Scope { return st.scope }

// BodyBytes counts the bytes received after the opening tag.
func (st *Stream) BodyBytes() int {
	if st.scope == ScopeNone {
		return 0
	}

	return st.buf.Len() - st.body
}

// Text is everything received so far.
func (st *Stream) Text() string { return st.buf.String() }
