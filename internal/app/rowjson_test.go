package app

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/results"
)

var rowJSONFields = []results.Field{
	{Name: "id", Type: results.TypeInt64},
	{Name: "user", Type: results.TypeStruct, Fields: []results.Field{
		{Name: "name", Type: results.TypeString},
		{Name: "tier", Type: results.TypeString},
	}},
	{Name: "tags", Type: results.TypeString, Repeated: true},
}

// testCols is the layout width these tests use.
const testCols = 80

func TestJSONWidth(t *testing.T) {
	width := func(v any) map[string]any { return map[string]any{"results": map[string]any{"json_width": v}} }

	cases := []struct {
		name string
		ui   map[string]any
		want int
	}{
		{"unset", nil, results.DefaultColumns},
		{"set", width(int64(100)), 100},
		{"at the minimum", width(int64(results.MinColumns)), results.MinColumns},
		{"at the maximum", width(int64(results.MaxColumns)), results.MaxColumns},
		{"under the minimum", width(int64(results.MinColumns - 1)), results.DefaultColumns},
		{"over the maximum", width(int64(results.MaxColumns + 1)), results.DefaultColumns},
		{"not a number", width("wide"), results.DefaultColumns},
	}

	for _, c := range cases {
		if got := JSONWidth(c.ui); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}

	// An invalid width warns with the rest of [ui.results].
	if _, _, warning := SpillLimit(width(int64(5))); !strings.Contains(warning, "json_width") {
		t.Errorf("warning %q", warning)
	}
}

func checkSpans(t *testing.T, v RowJSON) {
	t.Helper()

	end := 0
	for _, sp := range v.Spans {
		if sp.Start != end {
			t.Fatalf("spans: gap at %d", end)
		}

		end = sp.End
	}

	if end != len(v.Text) {
		t.Fatalf("spans cover %d of %d bytes", end, len(v.Text))
	}
}

func TestShownRowJSONWhole(t *testing.T) {
	row := []any{int64(7), []any{"Ana", nil}, []any{"a", "b"}}

	v := ShownRowJSON(rowJSONFields, row, testCols)
	if want := string(results.IndentRowJSON(rowJSONFields, row, testCols)); v.Text != want || v.Note != "" {
		t.Fatalf("text\n%s\nnote %q", v.Text, v.Note)
	}

	checkSpans(t, v)

	if sp := v.Spans[1]; sp.Kind != results.JSONKey || v.Text[sp.Start:sp.End] != `"id"` {
		t.Errorf("first key span = %+v", sp)
	}
}

// rowOfIndent returns a one-string row whose indented JSON is n bytes.
func rowOfIndent(n int) ([]results.Field, []any) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}}
	// A short row fits on one line; measure the frame of an expanded one.
	const wide = 200
	frame := len(results.IndentRowJSON(fields, []any{strings.Repeat("x", wide)}, testCols)) - wide

	return fields, []any{strings.Repeat("x", n-frame)}
}

func TestShownRowJSONTiers(t *testing.T) {
	// Control at the color bound: colored, no note.
	fields, row := rowOfIndent(RowJSONColorBytes)

	v := ShownRowJSON(fields, row, testCols)
	if len(v.Text) != RowJSONColorBytes || v.Note != "" || v.Spans == nil {
		t.Errorf("at the color bound: %d bytes, %d spans, note %q", len(v.Text), len(v.Spans), v.Note)
	}

	checkSpans(t, v)

	// One byte over: whole, plain, with a note naming the bound.
	fields, row = rowOfIndent(RowJSONColorBytes + 1)

	v = ShownRowJSON(fields, row, testCols)
	if len(v.Text) != RowJSONColorBytes+1 || v.Spans != nil || !strings.Contains(v.Note, "without colors") ||
		!strings.Contains(v.Note, "64 KiB") {
		t.Errorf("over the color bound: %d bytes, %d spans, note %q", len(v.Text), len(v.Spans), v.Note)
	}

	// Control at the plain bound: still shown.
	fields, row = rowOfIndent(RowJSONPlainBytes)
	if v = ShownRowJSON(fields, row, testCols); len(v.Text) != RowJSONPlainBytes {
		t.Errorf("at the plain bound: %d bytes, note %q", len(v.Text), v.Note)
	}

	// One byte over: not shown; the note gives the size and line count
	// and says the copy button still copies it.
	fields, row = rowOfIndent(RowJSONPlainBytes + 1)

	v = ShownRowJSON(fields, row, testCols)
	if v.Text != "" || v.Spans != nil || !strings.Contains(v.Note, Bytes(RowJSONPlainBytes+1)) ||
		!strings.Contains(v.Note, "(3 lines)") || !strings.Contains(v.Note, "copy button") {
		t.Errorf("over the plain bound: %d bytes, note %q", len(v.Text), v.Note)
	}
}

// rowOfCompact returns a one-string row whose compact JSON is n bytes.
func rowOfCompact(n int) ([]results.Field, []any) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}}
	frame := len(results.AppendRowJSON(nil, fields, []any{""}))

	return fields, []any{strings.Repeat("x", n-frame)}
}

// Past the copy cap the note no longer offers the copy button. A row
// this large is past results.MaxLayoutBytes, so it stays compact.
func TestShownRowJSONPastCopyCap(t *testing.T) {
	fields, row := rowOfCompact(MaxCopyBytes)
	if v := ShownRowJSON(fields, row, testCols); !strings.Contains(v.Note, "copy button") || !strings.Contains(v.Note, "(1 line)") {
		t.Errorf("at the copy cap: note %q", v.Note)
	}

	fields, row = rowOfCompact(MaxCopyBytes + 1)
	if v := ShownRowJSON(fields, row, testCols); strings.Contains(v.Note, "copy button") || !strings.Contains(v.Note, "Export") {
		t.Errorf("over the copy cap: note %q", v.Note)
	}
}

func TestShownRowJSONInvalidUTF8(t *testing.T) {
	fields := []results.Field{{Name: "j", Type: results.TypeJSON}}

	v := ShownRowJSON(fields, []any{"\"\x95\""}, testCols)
	if !strings.Contains(v.Text, "�") || strings.Contains(v.Text, "\x95") {
		t.Errorf("text %q", v.Text)
	}
}

// Replacing invalid UTF-8 can grow the text past a tier's bound: the
// tier follows the replaced text.
func TestShownRowJSONInvalidUTF8Tier(t *testing.T) {
	fields := []results.Field{{Name: "j", Type: results.TypeJSON}}
	value := `"` + strings.Repeat("\x95a", 30_000) + `"` // 60 KB, 120 KB once replaced

	v := ShownRowJSON(fields, []any{value}, testCols)
	if !utf8.ValidString(v.Text) || len(v.Text) <= RowJSONColorBytes || v.Spans != nil {
		t.Errorf("%d bytes, valid %v, %d spans, note %q", len(v.Text), utf8.ValidString(v.Text), len(v.Spans), v.Note)
	}

	value = `"` + strings.Repeat("\x95a", 400_000) + `"` // 800 KB, 1.6 MB once replaced
	if v = ShownRowJSON(fields, []any{value}, testCols); v.Text != "" || !strings.Contains(v.Note, "too large") {
		t.Errorf("%d bytes, note %q", len(v.Text), v.Note)
	}
}

func TestCopyRowForms(t *testing.T) {
	row := []any{int64(7), []any{"Ana", nil}, []any{"a", "b"}}

	for _, c := range []struct {
		form RowCopy
		want string
	}{
		{CopyRowJSON, string(results.AppendRowJSON(nil, rowJSONFields, row))},
		{CopyRowIndented, string(results.IndentRowJSON(rowJSONFields, row, testCols))},
		{CopyRowValues, "id\t7\nuser.name\tAna\nuser.tier\tnull\ntags[0]\ta\ntags[1]\tb\n"},
	} {
		if text, msg := CopyRow(c.form, rowJSONFields, row, testCols); text != c.want || msg != "" {
			t.Errorf("form %d: %q, message %q", c.form, text, msg)
		}
	}
}

// Each form copies at its limit and refuses one byte past it, naming the
// limit and pointing to Export.
func TestCopyRowLimit(t *testing.T) {
	row := []any{int64(7), []any{"Ana", nil}, []any{"a", "b"}}

	for _, form := range []RowCopy{CopyRowJSON, CopyRowIndented, CopyRowValues} {
		whole, _ := CopyRow(form, rowJSONFields, row, testCols)

		if text, msg := copyRow(form, rowJSONFields, row, testCols, len(whole), "the limit"); text != whole || msg != "" {
			t.Errorf("form %d at the limit: %q, message %q", form, text, msg)
		}

		text, msg := copyRow(form, rowJSONFields, row, testCols, len(whole)-1, "LIMIT")
		if text != "" || !strings.Contains(msg, "LIMIT") || !strings.Contains(msg, "Export") {
			t.Errorf("form %d past the limit: %q, message %q", form, text, msg)
		}
	}
}

// The real cap, crossed by one byte with a control at it.
func TestCopyRowMaxCopyBytes(t *testing.T) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}}
	frame := len(results.AppendRowJSON(nil, fields, []any{""}))

	at := []any{strings.Repeat("x", MaxCopyBytes-frame)}
	if text, msg := CopyRow(CopyRowJSON, fields, at, testCols); len(text) != MaxCopyBytes || msg != "" {
		t.Errorf("at the cap: %d bytes, message %q", len(text), msg)
	}

	over := []any{strings.Repeat("x", MaxCopyBytes-frame+1)}
	if text, msg := CopyRow(CopyRowJSON, fields, over, testCols); text != "" || !strings.Contains(msg, MaxCopyLabel) {
		t.Errorf("over the cap: %d bytes, message %q", len(text), msg)
	}
}

func TestWrapWords(t *testing.T) {
	for _, c := range []struct {
		in    string
		width int
		want  string
	}{
		{"", 10, ""},
		{"one two three", 7, "one two\nthree"},        // "one two" is exactly 7
		{"one two three", 6, "one\ntwo\nthree"},       // one byte under
		{"a verylongword b", 4, "a\nverylongword\nb"}, // a long word keeps its own line
		{"one\n\ntwo three", 5, "one\n\ntwo\nthree"},  // line breaks stay
	} {
		if got := WrapWords(c.in, c.width); got != c.want {
			t.Errorf("WrapWords(%q, %d) = %q, want %q", c.in, c.width, got, c.want)
		}
	}
}
