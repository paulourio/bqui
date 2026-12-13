package compose

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Markers placed in the query text sent to the agent.
const (
	markStmt    = "⟦STMT⟧"
	markStmtEnd = "⟦/STMT⟧"
	markSel     = "⟦SEL⟧"
	markSelEnd  = "⟦/SEL⟧"
	markCursor  = "⟦CURSOR⟧"
)

// Bounds of the query part of a prompt (docs/compose.md, Bounds).
const (
	// MaxQueryBytes caps the query text sent. A longer query is cut to the
	// target statement plus WindowLines lines on each side, and
	// <replace_document> is not offered.
	MaxQueryBytes = 256 << 10
	// WindowLines is the context kept on each side of the statement when
	// the query is cut.
	WindowLines = 100
	// MaxInstructionBytes caps the user's instruction.
	MaxInstructionBytes = 16 << 10
)

// Span is a byte range [Start, End) of the document.
type Span struct{ Start, End int }

// Empty reports whether the span holds no text.
func (s Span) Empty() bool { return s.End <= s.Start }

func union(a, b Span) Span { return Span{min(a.Start, b.Start), max(a.End, b.End)} }

// Request is what the editor knows when the user sends.
type Request struct {
	// Doc is the whole query text, the snapshot every later step refers to.
	Doc string
	// Statement is the statement holding the cursor or selection, from
	// bqpls/statements; empty when the document has none.
	Statement Span
	// Statements are all the document's statements, in order, from
	// bqpls/statements; nil when unknown. Check uses them to parse and
	// format only the statements an answer changes.
	Statements []Span
	// Cursor is the cursor offset; used when Selection is empty.
	Cursor int
	// Selection is the selected text; empty when nothing is selected.
	Selection Span
	// Instruction is the user's text.
	Instruction string
	// Tables is the rendered table block (RenderTables), or "".
	Tables string
}

// Prompt is a built request: the text sent and what an answer may do.
type Prompt struct {
	Text string
	// Scopes are the tags the reply may use.
	Scopes Scopes

	doc        string
	statement  Span
	statements []Span
	cursor     int
	selection  Span
}

// RequestError is a request that cannot be sent. Its text is what the
// box shows.
type RequestError string

func (e RequestError) Error() string { return string(e) }

// Request failures.
const (
	ErrEmptyInstruction RequestError = "Type an instruction first"
	ErrLongInstruction  RequestError = "The instruction is over 16 KiB"
	ErrLongStatement    RequestError = "The statement is over 256 KiB, too long to send"
)

// Build checks a request and renders the prompt text: the table block,
// the query with markers, the scopes on offer and the instruction.
func Build(r Request) (Prompt, error) {
	instr := strings.TrimSpace(r.Instruction)

	switch {
	case instr == "":
		return Prompt{}, ErrEmptyInstruction
	case len(instr) > MaxInstructionBytes:
		return Prompt{}, ErrLongInstruction
	}

	p := Prompt{doc: r.Doc, cursor: clamp(r.Cursor, len(r.Doc)), statement: clampSpan(r.Statement, len(r.Doc))}

	if sel := clampSpan(r.Selection, len(r.Doc)); !sel.Empty() {
		p.selection = sel
	}

	p.statement = p.targetStatement()

	for _, st := range r.Statements {
		if st = clampSpan(st, len(r.Doc)); !st.Empty() {
			p.statements = append(p.statements, st)
		}
	}

	window := Span{0, len(r.Doc)}
	if len(r.Doc) > MaxQueryBytes {
		var ok bool
		if window, ok = cutWindow(r.Doc, p.focus()); !ok {
			return Prompt{}, ErrLongStatement
		}
	}

	p.Scopes = p.Scopes.with(ScopeAnswer).with(ScopeQuestions)
	if p.selection.Empty() {
		p.Scopes = p.Scopes.with(ScopeInsert)
	} else {
		p.Scopes = p.Scopes.with(ScopeSelection)
	}

	if !p.statement.Empty() {
		p.Scopes = p.Scopes.with(ScopeStatement)
	}

	if window == (Span{0, len(r.Doc)}) {
		p.Scopes = p.Scopes.with(ScopeDocument)
	}

	var b strings.Builder

	if r.Tables != "" {
		b.WriteString("<tables>\n")
		b.WriteString(strings.TrimRight(r.Tables, "\n"))
		b.WriteString("\n</tables>\n\n")
	}

	b.WriteString("<query>\n")
	b.WriteString(p.marked(window))
	b.WriteString("\n</query>\n")

	if window != (Span{0, len(r.Doc)}) {
		first := strings.Count(r.Doc[:window.Start], "\n") + 1
		last := first + strings.Count(r.Doc[window.Start:window.End], "\n")
		fmt.Fprintf(&b, "\nThe query is long: this is lines %d–%d of %d. Text outside them is not shown.\n",
			first, last, strings.Count(r.Doc, "\n")+1)
	}

	fmt.Fprintf(&b, "\nAllowed tags: <%s>.\n\n", strings.Join(p.Scopes.Tags(), ">, <"))
	b.WriteString("<instruction>\n")
	b.WriteString(instr)
	b.WriteString("\n</instruction>\n")

	p.Text = b.String()

	return p, nil
}

// targetStatement widens the statement to cover the selection, or uses
// the selection alone when there is no statement.
func (p Prompt) targetStatement() Span {
	switch {
	case p.statement.Empty():
		return Span{}
	case p.selection.Empty():
		return p.statement
	default:
		return union(p.statement, p.selection)
	}
}

// focus is the text the window must show: the statement, the selection
// and the cursor.
func (p Prompt) focus() Span {
	f := Span{p.cursor, p.cursor}
	if !p.selection.Empty() {
		f = p.selection
	}

	if !p.statement.Empty() {
		f = union(f, p.statement)
	}

	return f
}

// marked renders the window of the document with the markers inserted.
func (p Prompt) marked(window Span) string {
	type mark struct {
		at   int
		text string
	}

	var marks []mark
	if !p.statement.Empty() {
		marks = append(marks, mark{p.statement.Start, markStmt})
	}

	if p.selection.Empty() {
		marks = append(marks, mark{p.cursor, markCursor})
	} else {
		marks = append(marks, mark{p.selection.Start, markSel}, mark{p.selection.End, markSelEnd})
	}

	if !p.statement.Empty() {
		marks = append(marks, mark{p.statement.End, markStmtEnd})
	}

	// At one offset the order above is the right one (an opening marker
	// before the cursor, the cursor before a closing marker), and a stable
	// sort keeps it.
	slices.SortStableFunc(marks, func(a, b mark) int { return cmp.Compare(a.at, b.at) })

	var b strings.Builder

	at := window.Start
	for _, m := range marks {
		if m.at < window.Start || m.at > window.End {
			continue
		}

		b.WriteString(p.doc[at:m.at])
		b.WriteString(m.text)
		at = m.at
	}

	b.WriteString(p.doc[at:window.End])

	return b.String()
}

// cutWindow returns the lines of the focus plus WindowLines on each
// side, fewer when that is over MaxQueryBytes. ok is false when the
// focus's own lines are over the limit.
func cutWindow(doc string, focus Span) (Span, bool) {
	core := lineSpan(doc, focus)
	if core.End-core.Start > MaxQueryBytes {
		return Span{}, false
	}

	for n := WindowLines; n >= 0; n /= 2 {
		w := Span{linesBefore(doc, core.Start, n), linesAfter(doc, core.End, n)}
		if w.End-w.Start <= MaxQueryBytes {
			return w, true
		}

		if n == 0 {
			break
		}
	}

	return core, true
}

// lineSpan widens s to whole lines, without the final newline.
func lineSpan(doc string, s Span) Span {
	start := strings.LastIndexByte(doc[:s.Start], '\n') + 1

	end := len(doc)
	if i := strings.IndexByte(doc[s.End:], '\n'); i >= 0 {
		end = s.End + i
	}

	return Span{start, end}
}

func linesBefore(doc string, start, n int) int {
	for ; n > 0 && start > 0; n-- {
		start = strings.LastIndexByte(doc[:start-1], '\n') + 1
	}

	return start
}

func linesAfter(doc string, end, n int) int {
	for ; n > 0 && end < len(doc); n-- {
		i := strings.IndexByte(doc[end+1:], '\n')
		if i < 0 {
			return len(doc)
		}

		end += 1 + i
	}

	return end
}

// Edit is an answer placed against the snapshot: Target is replaced by
// Text.
type Edit struct {
	Target Span
	Text   string
}

// Place turns a reply into an edit of the snapshot. An <answer> has no
// edit and reports ok false.
func (p Prompt) Place(r Reply) (Edit, bool) {
	switch r.Scope {
	case ScopeInsert:
		return Edit{Span{p.cursor, p.cursor}, glue(p.doc, p.cursor, r.Body)}, true
	case ScopeSelection:
		return Edit{p.selection, keepSpace(p.doc[p.selection.Start:p.selection.End], r.Body)}, true
	case ScopeStatement:
		body := strings.TrimSpace(r.Body)
		if strings.HasPrefix(p.doc[p.statement.End:], ";") {
			body = strings.TrimRightFunc(strings.TrimSuffix(body, ";"), unicode.IsSpace)
		}

		return Edit{p.statement, body}, true
	case ScopeDocument:
		body := r.Body
		if strings.HasSuffix(p.doc, "\n") && !strings.HasSuffix(body, "\n") {
			body += "\n"
		}

		return Edit{Span{0, len(p.doc)}, body}, true
	default:
		return Edit{}, false
	}
}

// Snapshot is the document text the prompt was built from.
func (p Prompt) Snapshot() string { return p.doc }

// Apply returns the snapshot with the edit made.
func (p Prompt) Apply(e Edit) string {
	return p.doc[:e.Target.Start] + e.Text + p.doc[e.Target.End:]
}

// glue inserts a space where the inserted text would fuse with a word on
// either side of the cursor, and a newline where the cursor sits in a
// line comment, which would otherwise swallow the inserted SQL.
func glue(doc string, at int, body string) string {
	if body == "" {
		return body
	}

	if inLineComment(doc[:at]) {
		return commentGlue(doc[at:], body)
	}

	if prev, _ := utf8.DecodeLastRuneInString(doc[:at]); isWord(prev) {
		if first, _ := utf8.DecodeRuneInString(body); isWord(first) {
			body = " " + body
		}
	}

	if next, _ := utf8.DecodeRuneInString(doc[at:]); isWord(next) {
		if last, _ := utf8.DecodeLastRuneInString(body); isWord(last) {
			body += " "
		}
	}

	return body
}

// commentGlue starts body on a new line, since the cursor sits in a line
// comment. When the comment goes on after the cursor, the rest goes on a
// line of its own, still a comment, so it does not become SQL.
func commentGlue(after, body string) string {
	if !strings.HasPrefix(body, "\n") {
		body = "\n" + body
	}

	rest, _, _ := strings.Cut(after, "\n")
	if strings.TrimSpace(rest) == "" {
		return body
	}

	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}

	body += "--"
	if r, _ := utf8.DecodeRuneInString(rest); !unicode.IsSpace(r) {
		body += " "
	}

	return body
}

// inLineComment reports whether text ends inside a -- or # comment. It
// reads only the last line, skipping quoted strings and /* */ comments
// that open on it; a string or block comment carried over from an earlier
// line is not tracked.
func inLineComment(text string) bool {
	line := text[strings.LastIndexByte(text, '\n')+1:]

	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '#', c == '-' && strings.HasPrefix(line[i:], "--"):
			return true
		case c == '/' && strings.HasPrefix(line[i:], "/*"):
			end := strings.Index(line[i+2:], "*/")
			if end < 0 {
				return false
			}

			i += end + 3
		case c == '\'' || c == '"' || c == '`':
			i = closingQuote(line, i)
			if i < 0 {
				return false
			}
		}
	}

	return false
}

// closingQuote returns the index of the quote that closes the one at
// line[open], skipping backslash escapes, or -1 when the line ends first.
func closingQuote(line string, open int) int {
	q := line[open]

	for i := open + 1; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case q:
			return i
		}
	}

	return -1
}

func isWord(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// keepSpace gives the new text the whitespace that surrounded the
// selection, so replacing "  foo\n" keeps the indent and the newline.
// An empty answer deletes the selection whole.
func keepSpace(old, body string) string {
	core := strings.TrimSpace(body)
	if core == "" {
		return ""
	}

	trimmed := strings.TrimLeftFunc(old, unicode.IsSpace)
	lead := old[:len(old)-len(trimmed)]
	trail := trimmed[len(strings.TrimRightFunc(trimmed, unicode.IsSpace)):]

	return lead + core + trail
}

// Refine renders a follow-up instruction in the same session. The answer
// replaces the previous one, against the same query.
func (p Prompt) Refine(instruction string) (string, error) {
	instr := strings.TrimSpace(instruction)

	switch {
	case instr == "":
		return "", ErrEmptyInstruction
	case len(instr) > MaxInstructionBytes:
		return "", ErrLongInstruction
	}

	return fmt.Sprintf("Revise your previous answer. It replaces that answer, against the same query and "+
		"markers as before.\nAllowed tags: <%s>.\n\n<instruction>\n%s\n</instruction>\n",
		strings.Join(p.Scopes.Tags(), ">, <"), instr), nil
}

// RetryParse renders the automatic retry after an answer that broke
// parsing.
func (p Prompt) RetryParse(parseErr string) string {
	return fmt.Sprintf("Your answer does not parse: %s\nFix it. If the change needs text outside the scope "+
		"you used, answer with a wider tag.\nAllowed tags: <%s>.\n",
		cutRunes(parseErr, MaxSummaryRunes), strings.Join((p.Scopes&^(1<<ScopeQuestions)).Tags(), ">, <"))
}

// FixDryRun renders a user-requested follow-up turn after BigQuery rejected
// the edited statement during a dry run.
func (p Prompt) FixDryRun(dryRunErr string) string {
	return fmt.Sprintf("BigQuery rejected your previous answer during a dry run:\n%s\n\n"+
		"Fix the error against the same query and markers as before. "+
		"If the fix needs text outside the scope you used, answer with a wider tag.\nAllowed tags: <%s>.\n",
		cutRunes(strings.TrimSpace(dryRunErr), MaxDryRunErrorRunes),
		strings.Join((p.Scopes&^(1<<ScopeQuestions)).Tags(), ">, <"))
}

func clamp(v, hi int) int { return min(max(v, 0), hi) }

func clampSpan(s Span, n int) Span {
	s = Span{clamp(s.Start, n), clamp(s.End, n)}
	if s.End < s.Start {
		return Span{s.Start, s.Start}
	}

	return s
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}

	return string([]rune(s)[:n-1]) + "…"
}
