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

func TestShownRowJSONCap(t *testing.T) {
	// Control at the cap: whole, no note.
	fields, row := rowOfIndent(MaxRowJSONBytes)

	v := ShownRowJSON(fields, row, testCols)
	if len(v.Text) != MaxRowJSONBytes || v.Note != "" {
		t.Errorf("at the cap: %d bytes, note %q", len(v.Text), v.Note)
	}

	// One byte over: cut, with a note naming the cap and the row's size.
	fields, row = rowOfIndent(MaxRowJSONBytes + 1)
	compact := results.AppendRowJSON(nil, fields, row)

	v = ShownRowJSON(fields, row, testCols)
	if len(v.Text) > MaxRowJSONBytes || !strings.Contains(v.Note, "Cut at 64 KiB") ||
		!strings.Contains(v.Note, Bytes(int64(len(compact)))) {
		t.Errorf("over the cap: %d bytes, note %q", len(v.Text), v.Note)
	}

	checkSpans(t, v)
}

func TestShownRowJSONInvalidUTF8(t *testing.T) {
	fields := []results.Field{{Name: "j", Type: results.TypeJSON}}

	v := ShownRowJSON(fields, []any{"\"\x95\""}, testCols)
	if !strings.Contains(v.Text, "�") || strings.Contains(v.Text, "\x95") {
		t.Errorf("text %q", v.Text)
	}
}

// Replacing invalid UTF-8 can grow the text; it stays within the cap.
func TestShownRowJSONInvalidUTF8Cap(t *testing.T) {
	fields := []results.Field{{Name: "j", Type: results.TypeJSON}}
	value := `"` + strings.Repeat("\x95a", 30_000) + `"` // 60 KB, 120 KB once replaced

	v := ShownRowJSON(fields, []any{value}, testCols)
	if len(v.Text) > MaxRowJSONBytes || !utf8.ValidString(v.Text) || !strings.Contains(v.Note, "Cut at 64 KiB") {
		t.Errorf("%d bytes, valid %v, note %q", len(v.Text), utf8.ValidString(v.Text), v.Note)
	}

	checkSpans(t, v)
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
