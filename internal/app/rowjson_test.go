package app

import (
	"runtime"
	"slices"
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

// rowOfNumbers returns a row with one repeated INT64 field of n one-digit
// numbers: n+1 colored keys and values, on lines of about testCols.
func rowOfNumbers(n int) ([]results.Field, []any) {
	fields := []results.Field{{Name: "n", Type: results.TypeInt64, Repeated: true}}

	values := make([]any, n)
	for i := range values {
		values[i] = int64(i % 10)
	}

	return fields, []any{values}
}

func TestShownRowJSONTiers(t *testing.T) {
	// Control at the color bound: colored, no note.
	fields, row := rowOfNumbers(RowJSONColorRuns - 1)

	v := ShownRowJSON(fields, row, testCols)
	if v.Note != "" || v.Spans == nil || v.Cuts != nil || results.CountJSONValues(v.Text) != RowJSONColorRuns {
		t.Errorf("at the color bound: %d bytes, %d spans, note %q", len(v.Text), len(v.Spans), v.Note)
	}

	checkSpans(t, v)

	// One value over: whole, plain, with a note naming the count and
	// the bound.
	fields, row = rowOfNumbers(RowJSONColorRuns)

	v = ShownRowJSON(fields, row, testCols)
	if v.Text != string(results.IndentRowJSON(fields, row, testCols)) || v.Spans != nil ||
		!strings.Contains(v.Note, "without colors") || !strings.Contains(v.Note, "100,001 keys and values, more than 100,000") {
		t.Errorf("over the color bound: %d bytes, %d spans, note %q", len(v.Text), len(v.Spans), v.Note)
	}

	// Control at the plain bound: still shown, its one long line cut.
	fields, row = rowOfIndent(RowJSONPlainBytes)
	if v = ShownRowJSON(fields, row, testCols); v.Text == "" || v.Note != "" || len(v.Cuts) != 1 {
		t.Errorf("at the plain bound: %d bytes, %d cuts, note %q", len(v.Text), len(v.Cuts), v.Note)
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

// rowWithLineOf returns a row whose second line, `  "s": "éé…é",`, is n runes,
// most of them two-byte runes, and that line's prefix.
func rowWithLineOf(n int) ([]results.Field, []any, string) {
	fields := []results.Field{
		{Name: "s", Type: results.TypeString},
		{Name: "k", Type: results.TypeBool},
	}
	prefix := `  "s": "`

	return fields, []any{strings.Repeat("é", n-len(prefix)-2), true}, prefix
}

func TestShownRowJSONLineCut(t *testing.T) {
	// Control: a line of exactly JSONLineRunes runes is whole.
	fields, row, _ := rowWithLineOf(JSONLineRunes)

	v := ShownRowJSON(fields, row, testCols)
	if lines := strings.Split(v.Text, "\n"); v.Cuts != nil || len(lines) != 4 || utf8.RuneCountInString(lines[1]) != JSONLineRunes {
		t.Fatalf("at the line bound: %d cuts, lines %.60q", len(v.Cuts), lines)
	}

	// Three runes over: the line keeps JSONLineRunes runes, cutting the
	// string before its last rune, quote and comma, then the note.
	fields, row, prefix := rowWithLineOf(JSONLineRunes + 3)

	v = ShownRowJSON(fields, row, testCols)
	if len(v.Cuts) != 1 || v.Note != "" {
		t.Fatalf("over the line bound: %d cuts, note %q", len(v.Cuts), v.Note)
	}

	lines := strings.Split(v.Text, "\n")
	want := prefix + strings.Repeat("é", JSONLineRunes-len(prefix)) + LineCutNote(3)

	if len(lines) != 4 || lines[1] != want || lines[2] != `  "k": true` {
		t.Fatalf("lines %.60q", lines)
	}

	if c := v.Cuts[0]; v.Text[c.Start:c.End] != LineCutNote(3) {
		t.Errorf("cut %+v is %q", c, v.Text[c.Start:c.End])
	}

	checkSpans(t, v)

	// The cut string ends at its note, the note is one span, and the key
	// on the next line is still a key.
	kinds := make([]results.JSONKind, 0, len(v.Spans))
	for _, sp := range v.Spans {
		kinds = append(kinds, sp.Kind)
	}

	wantKinds := []results.JSONKind{
		results.JSONPunct, results.JSONKey, results.JSONPunct, results.JSONString, results.JSONPunct,
		results.JSONPunct, results.JSONKey, results.JSONPunct, results.JSONLiteral, results.JSONPunct,
	}
	if !slices.Equal(kinds, wantKinds) {
		t.Errorf("kinds %v", kinds)
	}

	if sp := v.Spans[3]; sp.End != v.Cuts[0].Start {
		t.Errorf("string span %+v, cut %+v", sp, v.Cuts[0])
	}

	if sp := v.Spans[4]; sp.Start != v.Cuts[0].Start || sp.End != v.Cuts[0].End {
		t.Errorf("note span %+v, cut %+v", sp, v.Cuts[0])
	}
}

func TestCutLongLines(t *testing.T) {
	cases := []struct {
		in, want string
		cuts     int
	}{
		{"", "", 0},
		{"abc", "abc", 0},
		{"abcd", "abc" + LineCutNote(1), 1},
		{"abcd\n", "abc" + LineCutNote(1) + "\n", 1},
		{"abcdef\nab\nabcd", "abc" + LineCutNote(3) + "\nab\nabc" + LineCutNote(1), 2},
		{"\n\nabc\n", "\n\nabc\n", 0},
		{"ééééé", "ééé" + LineCutNote(2), 1},
	}

	for _, c := range cases {
		got, cuts := cutLongLines([]byte(c.in), 3)
		if got != c.want || len(cuts) != c.cuts {
			t.Errorf("cutLongLines(%q) = %q, %d cuts; want %q, %d", c.in, got, len(cuts), c.want, c.cuts)
		}

		for _, r := range cuts {
			if note := got[r.Start:r.End]; !strings.HasPrefix(note, "… ") || !strings.Contains(note, " more character") {
				t.Errorf("cutLongLines(%q): cut %+v is %q", c.in, r, note)
			}
		}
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
	if !utf8.ValidString(v.Text) || v.Text == "" || len(v.Cuts) != 1 {
		t.Errorf("%d bytes, valid %v, %d cuts, note %q", len(v.Text), utf8.ValidString(v.Text), len(v.Cuts), v.Note)
	}

	value = `"` + strings.Repeat("\x95a", 2_500_000) + `"` // 5 MB, 10 MB once replaced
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

// TestCopyRowValuesStreaming verifies P2-16: CopyRowValues matches
// results.ValuesText on complex nested rows (empty arrays, empty structs,
// nulls, bytes) and aborts early on oversized rows without materializing a
// full tree or base64-encoding an oversized []byte value.
func TestCopyRowValuesStreaming(t *testing.T) {
	fields := []results.Field{
		{Name: "id", Type: results.TypeInt64},
		{Name: "empty_arr", Type: results.TypeString, Repeated: true},
		{Name: "empty_struct", Type: results.TypeStruct},
		{Name: "nil_struct", Type: results.TypeStruct, Fields: []results.Field{{Name: "a", Type: results.TypeString}}},
		{Name: "raw", Type: results.TypeBytes},
		{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
			{Name: "k", Type: results.TypeString},
			{Name: "v", Type: results.TypeInt64},
		}},
	}
	row := []any{
		int64(9),
		[]any{},
		[]any{},
		nil,
		[]byte("hi"),
		[]any{[]any{"x", int64(1)}, []any{"y", nil}},
	}

	want, cut := results.ValuesText(results.Tree(fields, row), MaxCopyBytes)
	if cut {
		t.Fatal("control row unexpectedly cut")
	}

	got, msg := CopyRow(CopyRowValues, fields, row, testCols)
	if got != want || msg != "" {
		t.Fatalf("CopyRowValues mismatch:\ngot:  %q\nwant: %q\nmsg:  %q", got, want, msg)
	}

	// Oversized []byte value aborts immediately without base64 encoding.
	bigFields := []results.Field{{Name: "b", Type: results.TypeBytes}}
	bigRow := []any{make([]byte, MaxCopyBytes)}

	text, msg := CopyRow(CopyRowValues, bigFields, bigRow, testCols)
	if text != "" || !strings.Contains(msg, MaxCopyLabel) || !strings.Contains(msg, "Export") {
		t.Fatalf("oversized bytes: text=%q msg=%q", text, msg)
	}

	// Huge array aborts as soon as limit is exceeded.
	arrFields := []results.Field{{Name: "n", Type: results.TypeInt64, Repeated: true}}
	bigArr := make([]any, 100_000)
	for i := range bigArr {
		bigArr[i] = int64(i)
	}

	text, msg = copyRow(CopyRowValues, arrFields, []any{bigArr}, testCols, 256, "256 B")
	if text != "" || !strings.Contains(msg, "256 B") || !strings.Contains(msg, "Export") {
		t.Fatalf("oversized array: text=%q msg=%q", text, msg)
	}
}

// TestRowJSONLargeRowBoundedAllocs verifies P2-15: ShownRowJSON, CopyRowJSON,
// and CopyRowIndented refuse a 64 MiB row without materializing the full JSON
// buffer and produce exact note/refusal strings.
func TestRowJSONLargeRowBoundedAllocs(t *testing.T) {
	const rawSize = 64 << 20

	fields := []results.Field{{Name: "s", Type: results.TypeString}}
	row := []any{strings.Repeat("x", rawSize)}
	wantBytes := results.RowJSONBytes(fields, row)

	measureAlloc := func(fn func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		fn()
		runtime.ReadMemStats(&after)

		if after.TotalAlloc < before.TotalAlloc {
			return 0
		}

		return after.TotalAlloc - before.TotalAlloc
	}

	const maxAlloc = 4 << 20

	var shown RowJSON
	if alloc := measureAlloc(func() { shown = ShownRowJSON(fields, row, testCols) }); alloc > maxAlloc {
		t.Errorf("ShownRowJSON allocated %d bytes on 64 MiB row, want <= %d", alloc, maxAlloc)
	}

	wantNote := tooLargeNote(wantBytes, 1)
	if shown.Text != "" || shown.Note != wantNote {
		t.Errorf("ShownRowJSON = (%q, %q), want (\"\", %q)", shown.Text, shown.Note, wantNote)
	}

	var text, msg string
	if alloc := measureAlloc(func() { text, msg = CopyRow(CopyRowJSON, fields, row, testCols) }); alloc > maxAlloc {
		t.Errorf("CopyRowJSON allocated %d bytes on 64 MiB row, want <= %d", alloc, maxAlloc)
	}

	wantJSONRefusal := refusal("the row's JSON is "+Bytes(int64(wantBytes))+",", MaxCopyLabel)
	if text != "" || msg != wantJSONRefusal {
		t.Errorf("CopyRowJSON = (%q, %q), want (\"\", %q)", text, msg, wantJSONRefusal)
	}

	if alloc := measureAlloc(func() { text, msg = CopyRow(CopyRowIndented, fields, row, testCols) }); alloc > maxAlloc {
		t.Errorf("CopyRowIndented allocated %d bytes on 64 MiB row, want <= %d", alloc, maxAlloc)
	}

	wantIndentedRefusal := refusal("the row's indented JSON is "+Bytes(int64(wantBytes))+",", MaxCopyLabel)
	if text != "" || msg != wantIndentedRefusal {
		t.Errorf("CopyRowIndented = (%q, %q), want (\"\", %q)", text, msg, wantIndentedRefusal)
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
