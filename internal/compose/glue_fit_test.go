package compose

import (
	"strings"
	"testing"

	"github.com/paulourio/bqlang/formatter"
)

// TestCheckKeepsSemicolonBeforeComment: a document answer checked on its
// changed statements keeps the semicolon of a statement followed by a
// comment on its line, so the result still parses as three statements.
// The padding comment pushes the query past wholeFormatBytes, which
// takes the per-region path. Controls: a plain "SELECT 20;" line is still
// formatted, and the semicolon stays.
func TestCheckKeepsSemicolonBeforeComment(t *testing.T) {
	pad := "-- " + strings.Repeat("p", wholeFormatBytes) + "\n"

	for _, tc := range []struct {
		name, doc, answer string
		wantFormatted     bool
	}{
		{
			"comment after the semicolon",
			"SELECT 1;\nSELECT 2; -- keep inline note\nSELECT 3;\n",
			"SELECT 1;\nSELECT 20; -- keep inline note\nSELECT 3;\n",
			false,
		},
		{
			"answer adds a comment",
			"SELECT 1;\nSELECT 2;\nSELECT 3;\n",
			"SELECT 1;\nSELECT 20; -- added explanation\nSELECT 3;\n",
			false,
		},
		{
			"control: no comment",
			"SELECT 1;\nSELECT 2;\nSELECT 3;\n",
			"SELECT 1;\nselect   20;\nSELECT 3;\n",
			true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, answer := tc.doc+pad, tc.answer+pad
			lines := strings.SplitAfter(tc.doc, "\n")

			var stmts []Span

			at := 0
			for _, l := range lines[:3] {
				stmts = append(stmts, Span{at, at + strings.Index(l, ";")})
				at += len(l)
			}

			p, err := Build(Request{Doc: doc, Statements: stmts, Instruction: "x"})
			if err != nil {
				t.Fatal(err)
			}

			ed, _ := p.Place(Reply{Scope: ScopeDocument, Body: answer})
			chk := Check(p, ed, ScopeDocument, nil, true)
			out := p.Apply(chk.Edit)

			if chk.ParseError != "" {
				t.Fatalf("ParseError = %q", chk.ParseError)
			}

			if _, err := formatter.Format(out, nil); err != nil {
				t.Fatalf("result does not parse: %v\n%q", err, out[:80])
			}

			if chk.Formatted != tc.wantFormatted || !strings.Contains(out, "20;") {
				t.Fatalf("Formatted = %v, head %q", chk.Formatted, out[:60])
			}
		})
	}
}

// TestInsertAtCursorAfterLineComment: text inserted at a cursor inside a
// line comment starts on its own line; a comment that goes on after the
// cursor stays a comment. Control: a cursor after SQL glues with a space.
func TestInsertAtCursorAfterLineComment(t *testing.T) {
	const sql = "SELECT user_id, COUNT(*) AS n\nFROM `p.d.events`\nGROUP BY user_id"

	for _, tc := range []struct{ name, doc, cursorAfter, want string }{
		{"dash comment at the end", sql + " -- per user", "per user", sql + " -- per user\nHAVING COUNT(*) > 10"},
		{"hash comment at the end", sql + " # per user", "per user", sql + " # per user\nHAVING COUNT(*) > 10"},
		{"cursor inside the comment", sql + " -- per user", "-- per", sql + " -- per\nHAVING COUNT(*) > 10\n-- user"},
		{"control: dashes in a string", sql + " HAVING x = '--'", "'--'", sql + " HAVING x = '--'HAVING COUNT(*) > 10"},
		{"control: no comment", sql, "user_id", sql + " HAVING COUNT(*) > 10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor := strings.LastIndex(tc.doc, tc.cursorAfter) + len(tc.cursorAfter)

			p, err := Build(Request{Doc: tc.doc, Statement: Span{0, len(tc.doc)}, Cursor: cursor, Instruction: "x"})
			if err != nil {
				t.Fatal(err)
			}

			rep, err := ParseReply("<insert_at_cursor>\nHAVING COUNT(*) > 10\n</insert_at_cursor>", p.Scopes)
			if err != nil {
				t.Fatal(err)
			}

			ed, _ := p.Place(rep)
			if out := p.Apply(ed); out != tc.want {
				t.Fatalf("got  %q\nwant %q", out, tc.want)
			}
		})
	}
}
