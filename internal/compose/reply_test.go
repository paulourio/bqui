package compose

import (
	"errors"
	"strings"
	"testing"
)

const allScopes = Scopes(1<<ScopeInsert | 1<<ScopeSelection | 1<<ScopeStatement | 1<<ScopeDocument | 1<<ScopeAnswer)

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
		{name: "two kinds", text: "<answer>a</answer><replace_statement>b</replace_statement>", err: ErrManyEdits},
		{name: "same tag twice", text: "<answer>a</answer><answer>b</answer>", err: ErrManyEdits},
		{name: "unterminated", text: "<replace_statement>SELECT 1", err: ErrUnterminated},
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

			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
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
