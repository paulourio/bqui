package compose

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const allScopes = Scopes(1<<ScopeInsert | 1<<ScopeSelection | 1<<ScopeStatement | 1<<ScopeDocument | 1<<ScopeAnswer | 1<<ScopeQuestions)

func TestParseReply(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		allowed Scopes
		want    Reply
		err     error
	}{
		{
			name: "statement with summary and chatter",
			text: "Sure!\n<summary>Added a\n  HAVING clause.</summary>\n<replace_statement>\nSELECT 1\n</replace_statement>\nDone.",
			want: Reply{Scope: ScopeStatement, Body: "SELECT 1", Summary: "Added a HAVING clause."},
		},
		{
			name: "insert keeps inner newlines",
			text: "<insert_at_cursor>\nHAVING n > 10\n\n</insert_at_cursor>",
			want: Reply{Scope: ScopeInsert, Body: "HAVING n > 10\n"},
		},
		{
			name: "markdown fence inside the tag",
			text: "<replace_selection>\n```sql\nSELECT a\nFROM t\n```\n</replace_selection>",
			want: Reply{Scope: ScopeSelection, Body: "SELECT a\nFROM t"},
		},
		{
			name: "copied markers are dropped",
			text: "<replace_statement>⟦STMT⟧SELECT 1⟦CURSOR⟧⟦/STMT⟧</replace_statement>",
			want: Reply{Scope: ScopeStatement, Body: "SELECT 1"},
		},
		{
			name: "answer",
			text: "<answer>It joins orders to stores.</answer>",
			want: Reply{Scope: ScopeAnswer, Body: "It joins orders to stores."},
		},
		{
			name: "summary after the edit is ignored",
			text: "<answer>x</answer><summary>late</summary>",
			want: Reply{Scope: ScopeAnswer, Body: "x"},
		},
		{name: "no tag", text: "SELECT 1", err: ErrNoEdit},
		{
			// Gemini 4 Hydrogen (Low), asked to comment on the tags.
			name: "tag names inside the body are text",
			text: "<insert_at_cursor> -- <insert_at_cursor>: insert; <replace_statement>, <answer>: other</insert_at_cursor>",
			want: Reply{Scope: ScopeInsert, Body: " -- <insert_at_cursor>: insert; <replace_statement>, <answer>: other"},
		},
		{
			name: "tag names inside the summary are text",
			text: "<summary>Used <insert_at_cursor> for the HAVING.</summary><insert_at_cursor>HAVING n > 1</insert_at_cursor>",
			want: Reply{Scope: ScopeInsert, Body: "HAVING n > 1", Summary: "Used <insert_at_cursor> for the HAVING."},
		},
		{
			name: "an edit wins over an answer, which becomes the summary",
			text: "<answer>It scans the\n whole table.</answer>\n<replace_statement>SELECT 1</replace_statement>",
			want: Reply{Scope: ScopeStatement, Body: "SELECT 1", Summary: "It scans the whole table."},
		},
		{
			name: "a summary wins over an answer",
			text: "<summary>Filtered.</summary><replace_statement>SELECT 1</replace_statement><answer>a</answer>",
			want: Reply{Scope: ScopeStatement, Body: "SELECT 1", Summary: "Filtered."},
		},
		{
			name: "the last edit wins",
			text: "<insert_at_cursor>x</insert_at_cursor>\nBetter:\n<replace_statement>SELECT 2</replace_statement>",
			want: Reply{Scope: ScopeStatement, Body: "SELECT 2"},
		},
		{
			name: "the first answer wins among answers",
			text: "<answer>a</answer><answer>b</answer>",
			want: Reply{Scope: ScopeAnswer, Body: "a"},
		},
		{
			name:    "an edit not offered is skipped for one offered",
			text:    "<replace_document>SELECT 1</replace_document><replace_statement>SELECT 2</replace_statement>",
			allowed: allScopes &^ (1 << ScopeDocument),
			want:    Reply{Scope: ScopeStatement, Body: "SELECT 2"},
		},
		{
			name: "a complete edit before an unterminated one",
			text: "<insert_at_cursor>x</insert_at_cursor><replace_statement>SELECT",
			want: Reply{Scope: ScopeInsert, Body: "x"},
		},
		{name: "unterminated", text: "<replace_statement>SELECT 1", err: ErrUnterminated},
		{name: "closing tag of another scope", text: "<replace_statement>SELECT 1</answer>", err: ErrUnterminated},
		{
			name:    "scope not offered",
			text:    "<replace_document>SELECT 1</replace_document>",
			allowed: allScopes &^ (1 << ScopeDocument),
			err:     ErrScope,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed := tt.allowed
			if allowed == 0 {
				allowed = allScopes
			}

			got, err := ParseReply(tt.text, allowed)
			if !errors.Is(err, tt.err) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// A reply with CRLF or lone CR line ends gives the body an LF reply gives,
// plain or fenced; the LF reply is the control.
func TestParseReplyLineEnds(t *testing.T) {
	for _, tt := range []struct{ name, lf string }{
		{"plain", "<replace_statement>\nSELECT 1\nFROM t\n</replace_statement>"},
		{"fenced", "<replace_selection>\n```sql\nSELECT 1\nFROM t\n```\n</replace_selection>"},
	} {
		want, err := ParseReply(tt.lf, allScopes)
		if err != nil {
			t.Fatal(err)
		}

		if strings.Contains(want.Body, "\r") || !strings.Contains(want.Body, "SELECT 1\nFROM t") {
			t.Fatalf("%s LF: body %q", tt.name, want.Body)
		}

		for _, end := range []string{"\r\n", "\r"} {
			got, err := ParseReply(strings.ReplaceAll(tt.lf, "\n", end), allScopes)
			if err != nil || got.Body != want.Body || got.Scope != want.Scope {
				t.Errorf("%s with %q line ends: body %q scope %v, %v; want %q scope %v", tt.name, end, got.Body, got.Scope, err, want.Body, want.Scope)
			}
		}
	}
}

func TestSummaryBound(t *testing.T) {
	long := strings.Repeat("é", MaxSummaryRunes+50)

	r, err := ParseReply("<summary>"+long+"</summary><answer>x</answer>", allScopes)
	if err != nil {
		t.Fatal(err)
	}

	if n := len([]rune(r.Summary)); n != MaxSummaryRunes || !strings.HasSuffix(r.Summary, "…") {
		t.Errorf("summary %d runes", n)
	}

	at := strings.Repeat("é", MaxSummaryRunes)

	r, _ = ParseReply("<summary>"+at+"</summary><answer>x</answer>", allScopes)
	if r.Summary != at {
		t.Error("a summary at the bound was cut")
	}
}

func TestStream(t *testing.T) {
	var st Stream

	// The tag arrives split across chunks.
	for _, c := range []string{"<summary>s</summary>\n<repl", "ace_selec"} {
		st.Write(c)

		if st.Scope() != ScopeNone {
			t.Fatalf("scope %v before the tag completed", st.Scope())
		}
	}

	st.Write("tion>SEL")
	st.Write("ECT 1")

	if st.Scope() != ScopeSelection || st.BodyBytes() != len("SELECT 1") {
		t.Fatalf("scope %v, body %d", st.Scope(), st.BodyBytes())
	}

	// Once seen, the scope stays, even if another tag follows.
	st.Write("</replace_selection><answer>")

	if st.Scope() != ScopeSelection {
		t.Errorf("scope changed to %v", st.Scope())
	}

	if st.Text() != "<summary>s</summary>\n<replace_selection>SELECT 1</replace_selection><answer>" {
		t.Errorf("text %q", st.Text())
	}
}

func TestStreamEarliestTag(t *testing.T) {
	var st Stream

	st.Write("<answer>use <replace_statement> next time</answer>")

	if st.Scope() != ScopeAnswer {
		t.Errorf("scope %v, want the first tag", st.Scope())
	}
}

// A long reply arriving in tiny chunks stays linear: the stream searches
// only new text.
func TestStreamLong(t *testing.T) {
	var st Stream

	chunk := strings.Repeat("x", 64)
	for range 16 << 10 {
		st.Write(chunk)
	}

	st.Write("<answer>")

	if st.Scope() != ScopeAnswer || st.BodyBytes() != 0 {
		t.Errorf("scope %v, body %d", st.Scope(), st.BodyBytes())
	}
}

// A tag name inside the edit's SQL (a string literal holding
// </replace_statement>) stays part of the body, and a tag name mentioned
// in the prose before the edit neither ends the reply as unterminated nor
// joins the body.
func TestParseReplyTagNamesInSQLAndProse(t *testing.T) {
	allowed := Scopes(0).with(ScopeInsert).with(ScopeStatement).with(ScopeDocument).with(ScopeAnswer).with(ScopeQuestions)

	// Subcase A: SQL string literal contains the closing delimiter '</replace_statement>'.
	sqlWithLiteralTag := "SELECT REGEXP_EXTRACT(raw_xml, r'<replace_statement>(.*?)</replace_statement>') AS extracted\nFROM `proj.ds.prompt_logs`\nWHERE log_date = '2026-01-01'"
	rawReplyA := "<replace_statement>\n" + sqlWithLiteralTag + "\n</replace_statement>"

	gotA, errA := ParseReply(rawReplyA, allowed)
	if errA != nil {
		t.Fatalf("Subcase A unexpected error: %v", errA)
	}

	if gotA.Body != sqlWithLiteralTag {
		t.Errorf("body cut at the tag name in a SQL literal:\n  got:  %q\n  want: %q", gotA.Body, sqlWithLiteralTag)
	}

	// Subcase B: Prose outside tags mentions an unclosed tag name before a valid edit block.
	rawReplyB := "Instead of <insert_at_cursor>, I will rewrite the full statement:\n<replace_statement>\nSELECT 1 AS ok\n</replace_statement>"

	gotB, errB := ParseReply(rawReplyB, allowed)
	if errors.Is(errB, ErrUnterminated) {
		t.Errorf("a tag name in the prose made the reply unterminated: err=%q, reply=%+v", errB, gotB)
	}

	// Subcase C: Prose outside tags mentions the same opening tag name before the real edit block.
	rawReplyC := "I'll answer with <replace_statement> to include the WHERE clause:\n<replace_statement>\nSELECT 1 AS ok\n</replace_statement>"

	gotC, errC := ParseReply(rawReplyC, allowed)
	if errC == nil && gotC.Body != "SELECT 1 AS ok" {
		t.Errorf("a tag name in the prose joined the body:\n  got:  %q\n  want: %q", gotC.Body, "SELECT 1 AS ok")
	}
}
