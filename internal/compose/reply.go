package compose

import (
	"cmp"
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
	// ScopeQuestions is a round of questions for the user, answered in
	// the Compose window; it edits nothing.
	ScopeQuestions
)

var scopeTags = [...]string{
	ScopeInsert:    "insert_at_cursor",
	ScopeSelection: "replace_selection",
	ScopeStatement: "replace_statement",
	ScopeDocument:  "replace_document",
	ScopeAnswer:    "answer",
	ScopeQuestions: "questions",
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
	case ScopeQuestions:
		return "Asking"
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

	for s := ScopeInsert; s <= ScopeQuestions; s++ {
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
	// Questions is the round a ScopeQuestions reply asks.
	Questions Questions
}

// ReplyError is a reply that cannot be applied. Its text is what the box
// shows.
type ReplyError string

func (e ReplyError) Error() string { return string(e) }

// Reply failures.
const (
	ErrNoEdit       ReplyError = "The agent's reply had no edit"
	ErrUnterminated ReplyError = "The agent's reply ended inside its edit"
	ErrScope        ReplyError = "The agent's reply used a scope it was not offered"
)

// ParseReply extracts the edit of a complete reply. Text outside the tags
// is ignored, and so is a tag name inside another tag's body, such as a
// SQL comment that mentions <answer>. A reply should hold one tag, but
// small models sometimes send more, so ParseReply makes the best of it:
// an edit wins over questions and over an <answer>, whose text then
// serves as the summary, and the last edit wins over earlier ones, since
// a model that restates its edit corrects it. When questions are
// allowed, a reply that asks without the tag (an <answer> or bare text
// ending with a question mark) becomes a round of questions. The scope
// must be in allowed. CRLF and lone CR line ends are read as LF, so the
// edit merges with the LF lines of the editor's text.
func ParseReply(text string, allowed Scopes) (Reply, error) {
	if strings.IndexByte(text, '\r') >= 0 {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	}

	blocks, unterminated := tagBlocks(text)

	var edit, answer, asked, refused *tagBlock

	for i := range blocks {
		b := &blocks[i]

		switch {
		case !allowed.Has(b.scope):
			refused = cmp.Or(refused, b)
		case b.scope == ScopeAnswer:
			answer = cmp.Or(answer, b)
		case b.scope == ScopeQuestions:
			if _, ok := parseQuestions(text[b.body:b.end]); ok {
				asked = cmp.Or(asked, b)
			}
		default:
			edit = b
		}
	}

	pick := cmp.Or(edit, asked, answer)
	asks := allowed.Has(ScopeQuestions)

	switch {
	case pick == answer && pick != nil && asks && asksInText(text[pick.body:pick.end]):
		return Reply{Scope: ScopeQuestions, Questions: textQuestions(text[pick.body:pick.end])}, nil
	case pick != nil:
	case refused != nil:
		return Reply{}, fmt.Errorf("%w: <%s>", ErrScope, refused.scope.Tag())
	case unterminated:
		return Reply{}, ErrUnterminated
	case asks && len(blocks) == 0 && strings.TrimSpace(text) != "" && asksInText(text):
		return Reply{Scope: ScopeQuestions, Questions: textQuestions(text)}, nil
	default:
		return Reply{}, ErrNoEdit
	}

	if pick == asked {
		q, _ := parseQuestions(text[pick.body:pick.end])

		return Reply{Scope: ScopeQuestions, Questions: q, Summary: summary(text[:pick.open])}, nil
	}

	r := Reply{Scope: pick.scope, Body: cleanBody(text[pick.body:pick.end]), Summary: summary(text[:pick.open])}
	if r.Summary == "" && pick != answer && answer != nil {
		r.Summary = cutRunes(strings.Join(strings.Fields(text[answer.body:answer.end]), " "), MaxSummaryRunes)
	}

	return r, nil
}

// tagBlock is one scope tag of a reply: text[open:] starts with the
// opening tag, and text[body:end] is its content.
type tagBlock struct {
	scope           Scope
	open, body, end int
}

// tagBlocks lists the reply's top-level scope tags in order. Scanning
// resumes after each closing tag, and skips a <summary>, so tags inside a
// body or a summary are text. unterminated reports an opening tag that is
// never closed.
func tagBlocks(text string) (blocks []tagBlock, unterminated bool) {
	for pos := 0; ; {
		scope, at := firstTag(text, pos)
		if scope == ScopeNone {
			return blocks, unterminated
		}

		if s := strings.Index(text[pos:at], "<summary>"); s >= 0 {
			if n := strings.Index(text[pos+s:], "</summary>"); n >= 0 && pos+s+n > at {
				pos += s + n + len("</summary>")

				continue
			}
		}

		openTag := "<" + scope.Tag() + ">"
		closeTag := "</" + scope.Tag() + ">"
		body := at + len(openTag)

		end, reanchoredAt := scanBlockEnd(text, at, body, scope, openTag, closeTag)
		if end < 0 {
			unterminated = true
			pos = body

			continue
		}

		if reanchoredAt >= 0 {
			at = reanchoredAt
			body = at + len(openTag)
		}

		blocks = append(blocks, tagBlock{scope: scope, open: at, body: body, end: end})
		pos = end + len(closeTag)
	}
}

func scanBlockEnd(text string, at, body int, scope Scope, openTag, closeTag string) (end, reanchoredAt int) {
	sqlScope := scope != ScopeAnswer && scope != ScopeQuestions
	canReanchor := !isStandaloneTagLine(text, at, body)
	reanchoredAt = -1

	for i := body; i < len(text); {
		if sqlScope {
			switch {
			case strings.HasPrefix(text[i:], "/*"):
				if k := strings.Index(text[i+2:], "*/"); k >= 0 {
					i += 2 + k + 2

					continue
				}
			case strings.HasPrefix(text[i:], "'''") || strings.HasPrefix(text[i:], `"""`):
				i = skipTripleQuoted(text, i, isRawPrefix(text, i))

				continue
			case text[i] == '\'' || text[i] == '"':
				i = skipQuotedLine(text, i, isRawPrefix(text, i))

				continue
			case text[i] == '`':
				i = skipQuotedLine(text, i, false)

				continue
			}
		}

		if strings.HasPrefix(text[i:], closeTag) {
			return i, reanchoredAt
		}

		if canReanchor && strings.HasPrefix(text[i:], openTag) && isStandaloneTagLine(text, i, i+len(openTag)) {
			reanchoredAt = i
			i += len(openTag)

			continue
		}

		i++
	}

	return -1, -1
}

func isStandaloneTagLine(text string, start, end int) bool {
	for i := start - 1; i >= 0 && text[i] != '\n'; i-- {
		if text[i] != ' ' && text[i] != '\t' {
			return false
		}
	}

	for i := end; i < len(text) && text[i] != '\n'; i++ {
		if text[i] != ' ' && text[i] != '\t' && text[i] != '\r' {
			return false
		}
	}

	return true
}

func isIdentByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isRawPrefix(text string, quoteAt int) bool {
	if quoteAt == 0 {
		return false
	}

	c := text[quoteAt-1]
	if c == 'r' || c == 'R' {
		if quoteAt == 1 || !isIdentByte(text[quoteAt-2]) {
			return true
		}

		if (text[quoteAt-2] == 'b' || text[quoteAt-2] == 'B') && (quoteAt == 2 || !isIdentByte(text[quoteAt-3])) {
			return true
		}
	}

	if (c == 'b' || c == 'B') && quoteAt >= 2 && (text[quoteAt-2] == 'r' || text[quoteAt-2] == 'R') {
		return quoteAt == 2 || !isIdentByte(text[quoteAt-3])
	}

	return false
}

func skipTripleQuoted(text string, start int, raw bool) int {
	delim := text[start : start+3]
	for i := start + 3; i < len(text); {
		if !raw && text[i] == '\\' && i+1 < len(text) {
			i += 2

			continue
		}

		if strings.HasPrefix(text[i:], delim) {
			return i + 3
		}

		i++
	}

	return len(text)
}

func skipQuotedLine(text string, start int, raw bool) int {
	q := text[start]
	i := start + 1

	for i < len(text) && text[i] != '\n' {
		if !raw && text[i] == '\\' && i+1 < len(text) && text[i+1] != '\n' {
			i += 2

			continue
		}

		if text[i] == q {
			return i + 1
		}

		i++
	}

	return i
}

// firstTag finds the earliest opening scope tag at or after from.
func firstTag(text string, from int) (Scope, int) {
	best, at := ScopeNone, -1

	for s := ScopeInsert; s <= ScopeQuestions; s++ {
		if i := strings.Index(text[from:], "<"+s.Tag()+">"); i >= 0 && (at < 0 || from+i < at) {
			best, at = s, from+i
		}
	}

	return best, at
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

	return unfence(s)
}

// unfence is the content of s when s is one Markdown code fence, else s.
func unfence(s string) string {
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
	best, at := firstTag(text, max(0, st.seen-maxTagLen))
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
