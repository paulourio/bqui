package compose

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Bounds of one round of questions (docs/compose.md, Bounds).
const (
	MaxQuestions     = 6
	MaxOptions       = 8
	MaxQuestionRunes = 500
	MaxOptionRunes   = 200
	MaxIntroRunes    = 2000
	// MaxResponseRunes caps each field the user fills in: an open
	// question's text, a comment, the round's note.
	MaxResponseRunes = 2000
)

// QuestionKind is how a question is answered.
type QuestionKind string

// Question kinds, the values of the kind attribute.
const (
	KindSingle QuestionKind = "single" // radio buttons
	KindMulti  QuestionKind = "multi"  // check boxes
	KindText   QuestionKind = "text"   // a text field
)

// Question is one question of a round.
type Question struct {
	Kind    QuestionKind `json:"kind"`
	Text    string       `json:"text"`
	Options []string     `json:"options,omitempty"`
}

// Questions is one round of questions from the agent.
type Questions struct {
	Intro string     `json:"intro,omitempty"`
	Items []Question `json:"items"`
	// Cut reports that the agent asked more than the bounds allow; the
	// window says so.
	Cut bool `json:"cut,omitempty"`
}

// Response is the user's answer to one question.
type Response struct {
	// Choices are the indexes of the options picked, ascending.
	Choices []int `json:"choices,omitempty"`
	// Text is an open question's answer.
	Text    string `json:"text,omitempty"`
	Comment string `json:"comment,omitempty"`
}

// Responses are the user's answers to one round.
type Responses struct {
	Items []Response `json:"items"`
	// Note is the round's "Anything else" field.
	Note string `json:"note,omitempty"`
}

// Response failures, shown in the Compose window.
const (
	ErrLongResponse  RequestError = "An answer is over 2,000 characters"
	ErrLongResponses RequestError = "The answers are over 16 KiB"
)

// parseQuestions reads the body of a <questions> tag. ok is false when
// the body holds neither a question nor an intro.
func parseQuestions(body string) (Questions, bool) {
	var q Questions

	intro, rest := splitIntro(body)
	first := questionOpen(rest, 0)

	if intro == "" && first >= 0 {
		intro = rest[:first]
	} else if intro == "" {
		intro = rest
	}

	q.Intro = cutRunes(strings.TrimSpace(stripMarkers(intro)), MaxIntroRunes)

	for at := first; at >= 0; {
		gt := strings.IndexByte(rest[at:], '>')
		if gt < 0 {
			break
		}

		attrs := rest[at+len("<question") : at+gt]
		start := at + gt + 1
		next := questionOpen(rest, start)

		end := len(rest)
		if n := strings.Index(rest[start:], "</question>"); n >= 0 && (next < 0 || start+n < next) {
			end = start + n
		} else if next >= 0 {
			end = next
		}

		if item, ok := parseQuestion(attrs, rest[start:end]); ok {
			if len(q.Items) == MaxQuestions {
				q.Cut = true

				break
			}

			q.Cut = q.Cut || len(item.Options) > MaxOptions
			item.Options = item.Options[:min(len(item.Options), MaxOptions)]
			q.Items = append(q.Items, item)
		}

		at = next
	}

	if len(q.Items) == 0 && q.Intro != "" {
		q.Items = []Question{{Kind: KindText}}
	}

	return q, len(q.Items) > 0
}

// splitIntro takes the <intro> out of a <questions> body.
func splitIntro(body string) (intro, rest string) {
	open := strings.Index(body, "<intro>")
	if open < 0 {
		return "", body
	}

	n := strings.Index(body[open:], "</intro>")
	if n < 0 {
		return "", body
	}

	return body[open+len("<intro>") : open+n], body[:open] + body[open+n+len("</intro>"):]
}

// questionOpen finds the next "<question" opening tag at or after from,
// skipping "<questions>".
func questionOpen(s string, from int) int {
	for from < len(s) {
		i := strings.Index(s[from:], "<question")
		if i < 0 {
			return -1
		}

		at := from + i
		if c := s[at+len("<question"):]; c != "" && (c[0] == '>' || c[0] == ' ' || c[0] == '\t' || c[0] == '\n') {
			return at
		}

		from = at + 1
	}

	return -1
}

// parseQuestion reads one <question>: its kind attribute and its body,
// whose list items are the options and whose other lines are the text.
func parseQuestion(attrs, body string) (Question, bool) {
	var (
		text []string
		q    Question
	)

	for line := range strings.Lines(stripMarkers(body)) {
		if opt, ok := listItem(line); ok {
			if opt != "" {
				q.Options = append(q.Options, cutRunes(opt, MaxOptionRunes))
			}

			continue
		}

		if t := strings.TrimSpace(line); t != "" {
			text = append(text, t)
		}
	}

	q.Text = cutRunes(strings.Join(strings.Fields(strings.Join(text, " ")), " "), MaxQuestionRunes)
	q.Kind = questionKind(attr(attrs, "kind", "type"), len(q.Options) > 0)

	if q.Kind == KindText {
		q.Options = nil
	}

	return q, q.Text != "" || len(q.Options) > 0
}

// questionKind normalizes a kind attribute. A question that lists
// options is a choice whatever its kind says (single unless multi), and
// one without options is text.
func questionKind(kind string, options bool) QuestionKind {
	switch strings.ToLower(kind) {
	case "single", "radio", "one", "choice":
		if options {
			return KindSingle
		}
	case "multi", "multiple", "checkbox", "checkboxes", "many":
		if options {
			return KindMulti
		}
	}

	if options {
		return KindSingle
	}

	return KindText
}

// attr reads the first of names from a tag's attributes, quoted or not.
func attr(attrs string, names ...string) string {
	for _, name := range names {
		i := strings.Index(strings.ToLower(attrs), name+"=")
		if i < 0 {
			continue
		}

		v := attrs[i+len(name)+1:]
		if v != "" && (v[0] == '"' || v[0] == '\'') {
			if n := strings.IndexByte(v[1:], v[0]); n >= 0 {
				return v[1 : n+1]
			}

			return v[1:]
		}

		if n := strings.IndexFunc(v, unicode.IsSpace); n >= 0 {
			return v[:n]
		}

		return v
	}

	return ""
}

// listItem reports whether line is a Markdown list item ("- x", "* x",
// "• x", "1. x", "1) x") and returns its text, with a "[ ]" or "( )"
// check box removed.
func listItem(line string) (string, bool) {
	t := strings.TrimSpace(line)

	switch {
	case strings.HasPrefix(t, "- "), strings.HasPrefix(t, "* "):
		t = t[2:]
	case strings.HasPrefix(t, "• "):
		t = t[len("• "):]
	default:
		n := 0
		for n < len(t) && n < 3 && t[n] >= '0' && t[n] <= '9' {
			n++
		}

		if n == 0 || n+1 >= len(t) || (t[n] != '.' && t[n] != ')') || t[n+1] != ' ' {
			return "", false
		}

		t = t[n+2:]
	}

	for _, box := range []string{"[ ] ", "[x] ", "( ) "} {
		t = strings.TrimPrefix(t, box)
	}

	return strings.Join(strings.Fields(t), " "), true
}

func stripMarkers(s string) string { return markers.Replace(s) }

// asksInText reports whether a reply without questions still asks the
// user something: its last sentence ends with a question mark.
func asksInText(text string) bool {
	t := strings.TrimRightFunc(text, unicode.IsSpace)
	r, _ := utf8.DecodeLastRuneInString(t)

	return r == '?' || r == '？'
}

// textQuestions is the round made from a reply that asks without the
// tag: its text as the intro and one open question.
func textQuestions(text string) Questions {
	return Questions{
		Intro: cutRunes(strings.TrimSpace(stripMarkers(text)), MaxIntroRunes),
		Items: []Question{{Kind: KindText}},
	}
}

// Respond renders the user's answers to a round as the next turn, against
// the same query and markers as the request.
func (p Prompt) Respond(q Questions, r Responses) (string, error) {
	if ResponsesBytes(r) > MaxInstructionBytes {
		return "", ErrLongResponses
	}

	var b strings.Builder

	fmt.Fprintf(&b, "Answers to your questions. Make the change against the same query and markers as before.\n"+
		"Ask again with <questions> only if something essential is still unclear.\nAllowed tags: <%s>.\n\n<answers>\n",
		strings.Join(p.Scopes.Tags(), ">, <"))

	for i, item := range q.Items {
		var res Response
		if i < len(r.Items) {
			res = r.Items[i]
		}

		if long(res.Text) || long(res.Comment) {
			return "", ErrLongResponse
		}

		b.WriteString(strconv.Itoa(i+1) + ". ")

		if item.Text != "" {
			b.WriteString(item.Text)
		} else {
			b.WriteString("(your message above)")
		}

		b.WriteString("\nAnswer: " + responseText(item, res) + "\n")

		if c := strings.TrimSpace(res.Comment); c != "" {
			b.WriteString("Comment: " + oneLineText(c) + "\n")
		}
	}

	if long(r.Note) {
		return "", ErrLongResponse
	}

	if n := strings.TrimSpace(r.Note); n != "" {
		b.WriteString("Anything else: " + oneLineText(n) + "\n")
	}

	b.WriteString("</answers>\n")

	return b.String(), nil
}

// ResponsesBytes is the size of the user's own text in r, bounded by
// MaxInstructionBytes like an instruction.
func ResponsesBytes(r Responses) int {
	n := len(r.Note)
	for _, x := range r.Items {
		n += len(x.Text) + len(x.Comment)
	}

	return n
}

func long(s string) bool { return utf8.RuneCountInString(s) > MaxResponseRunes }

// responseText is one answer as the agent reads it.
func responseText(q Question, r Response) string {
	if q.Kind == KindText {
		if t := strings.TrimSpace(r.Text); t != "" {
			return oneLineText(t)
		}

		return "none given; use your judgment"
	}

	var picked []string

	for _, c := range r.Choices {
		if c >= 0 && c < len(q.Options) {
			picked = append(picked, q.Options[c])
		}
	}

	if len(picked) == 0 {
		return "none given; use your judgment"
	}

	if q.Kind == KindSingle {
		return picked[0]
	}

	return strings.Join(picked, "; ")
}

// oneLineText keeps a multi-line answer readable inside the list: lines
// after the first are indented.
func oneLineText(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\n  ")
}
