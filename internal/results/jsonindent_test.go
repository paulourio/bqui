package results

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

type indentFixture struct {
	name   string
	fields []Field
	row    []any
}

// deepField nests a one-field STRUCT depth times around an INT64 leaf.
func deepField(depth int) (Field, any) {
	f, v := Field{Name: "leaf", Type: TypeInt64}, any(int64(7))
	for i := range depth {
		f = Field{Name: "d" + string(rune('a'+i%26)), Type: TypeStruct, Fields: []Field{f}}
		v = []any{v}
	}

	return f, v
}

func indentFixtures() []indentFixture {
	deep, deepV := deepField(24)

	return []indentFixture{
		{"orders", ordersFields(), order(1001, "Ana", nil, item("A-1", 2, "x", "y"), item("B-7", 1))},
		{"nulls", ordersFields(), []any{nil, nil, nil}},
		{"empty repeated", ordersFields(), order(1, "", nil)},
		{"scalars", []Field{
			{Name: "n", Type: TypeNumeric},
			{Name: "b", Type: TypeBytes},
			{Name: "nan", Type: TypeFloat64},
			{Name: "inf", Type: TypeFloat64},
			{Name: "f", Type: TypeFloat64},
			{Name: "ok", Type: TypeBool},
			{Name: "neg", Type: TypeInt64},
		}, []any{"123.4500", []byte("hello bytes"), math.NaN(), math.Inf(-1), -1.5e-7, true, int64(-42)}},
		{"escapes", []Field{{Name: `k"\` + "\t", Type: TypeString}, {Name: "s", Type: TypeString}}, []any{
			"q\" b\\ \n\r\t\x01\x1f <&>  ", `A not an escape`,
		}},
		{"utf8", []Field{{Name: "名前", Type: TypeString}, {Name: "e", Type: TypeString, Repeated: true}}, []any{
			"日本語のテキスト ✓ é", []any{"😀🎉", "ça", ""},
		}},
		{"json value", []Field{{Name: "j", Type: TypeJSON}, {Name: "bad", Type: TypeJSON}}, []any{
			`{"a": [1, [2, {"b": null}], []], "c": {}, "d": "x y", "e": -0.5e+3, "f": [true, false]}`, `{not json`,
		}},
		{"empty containers", []Field{
			{Name: "s", Type: TypeStruct},
			{Name: "r", Type: TypeInt64, Repeated: true},
			{Name: "rs", Type: TypeStruct, Repeated: true, Fields: []Field{{Name: "x", Type: TypeInt64}}},
		}, []any{[]any{}, []any{}, []any{[]any{nil}, []any{int64(3)}}}},
		{"deep", []Field{deep, {Name: "after", Type: TypeString}}, []any{deepV, "tail"}},
	}
}

// squeeze drops the whitespace outside strings from a prefix of JSON.
func squeeze(s string) string {
	var b strings.Builder

	inStr, esc := false, false

	for i := range len(s) {
		c := s[i]

		switch {
		case esc:
			esc = false
		case inStr && c == '\\':
			esc = true
		case c == '"':
			inStr = !inStr
		case !inStr && isSpace(c):
			continue
		}

		b.WriteByte(c)
	}

	return b.String()
}

// checkLimit asserts the IndentRowJSONLimit contract for one limit: full
// is IndentRowJSON's output and compact AppendRowJSON's.
func checkLimit(t *testing.T, name, full, compact string, got IndentedRow, limit, slack int) {
	t.Helper()

	if len(got.Text) > limit {
		t.Fatalf("%s limit %d: %d bytes", name, limit, len(got.Text))
	}

	// A JSON-typed value can hold invalid UTF-8 that json.Compact keeps.
	if utf8.ValidString(full) && !utf8.ValidString(got.Text) {
		t.Fatalf("%s limit %d: invalid UTF-8 %q", name, limit, got.Text)
	}

	// The layout changes only whitespace, so the text's values are a
	// prefix of the compact encoding. A row within the slack is laid out
	// whole, so its text is also a prefix of the full layout.
	if !strings.HasPrefix(compact, squeeze(got.Text)) {
		t.Fatalf("%s limit %d: values differ from the compact encoding:\n%s", name, limit, got.Text)
	}

	if len(compact) <= limit+slack && !strings.HasPrefix(full, got.Text) {
		t.Fatalf("%s limit %d: not a prefix of the layout:\n%s", name, limit, got.Text)
	}

	if got.Cut != (got.Text != full) {
		t.Fatalf("%s limit %d: Cut %v, text %d of %d bytes", name, limit, got.Cut, len(got.Text), len(full))
	}

	if limit >= len(full) && got.Cut {
		t.Fatalf("%s limit %d: cut a %d-byte row", name, limit, len(full))
	}
}

func TestIndentRowJSONLimitPrefix(t *testing.T) {
	for _, fx := range indentFixtures() {
		full := string(IndentRowJSON(fx.fields, fx.row, testCols))
		compact := AppendRowJSON(nil, fx.fields, fx.row)

		for _, slack := range []int{0, 3, indentSlack} {
			for limit := 0; limit <= len(full)+8; limit++ {
				got := indentRowJSONLimit(fx.fields, fx.row, limit, testCols, slack)
				checkLimit(t, fx.name, full, string(compact), got, limit, slack)

				if got.CompactBytes != len(compact) {
					t.Fatalf("%s: CompactBytes %d, want %d", fx.name, got.CompactBytes, len(compact))
				}
			}
		}
	}
}

func TestIndentRowJSONLimitBound(t *testing.T) {
	fx := indentFixtures()[0]
	full := string(IndentRowJSON(fx.fields, fx.row, testCols))

	// At the bound: whole.
	if got := IndentRowJSONLimit(fx.fields, fx.row, len(full), testCols); got.Cut || got.Text != full {
		t.Errorf("limit = len: cut %v, %d of %d bytes", got.Cut, len(got.Text), len(full))
	}

	// One byte under: cut.
	if got := IndentRowJSONLimit(fx.fields, fx.row, len(full)-1, testCols); !got.Cut || len(got.Text) >= len(full) {
		t.Errorf("limit = len-1: cut %v, %d bytes", got.Cut, len(got.Text))
	}
}

func TestIndentRowJSONLimitBigRows(t *testing.T) {
	const limit = 64 << 10

	strField := []Field{{Name: "s", Type: TypeString}}

	// One 10 MiB ASCII string: a single line, cut mid-line at the limit.
	big := []any{strings.Repeat("a", 10<<20)}

	got := IndentRowJSONLimit(strField, big, limit, testCols)
	if !got.Cut || len(got.Text) != limit || !strings.HasPrefix(got.Text, "{\n  \"s\": \"aaa") {
		t.Errorf("ascii: cut %v, %d bytes, %.20q", got.Cut, len(got.Text), got.Text)
	}

	if got.CompactBytes != len(AppendRowJSON(nil, strField, big)) {
		t.Errorf("ascii: CompactBytes %d", got.CompactBytes)
	}

	// Three-byte runes: the cut backs off to a rune start.
	got = IndentRowJSONLimit(strField, []any{strings.Repeat("語", 4<<20)}, limit, testCols)
	if !got.Cut || len(got.Text) > limit || len(got.Text) < limit-2 || !utf8.ValidString(got.Text) {
		t.Errorf("runes: cut %v, %d bytes, valid %v", got.Cut, len(got.Text), utf8.ValidString(got.Text))
	}

	// Many short lines: the cut ends at a line break of the full indent.
	fields := []Field{{Name: "items", Type: TypeStruct, Repeated: true, Fields: []Field{
		{Name: "a", Type: TypeInt64},
		{Name: "b", Type: TypeString},
		{Name: "c", Type: TypeBool},
		{Name: "d", Type: TypeFloat64},
		{Name: "e", Type: TypeString},
	}}}

	items := make([]any, 100_000)
	for i := range items {
		items[i] = []any{int64(i), "text", i%2 == 0, 1.5, nil}
	}

	row := []any{items}

	got = IndentRowJSONLimit(fields, row, limit, testCols)
	if !got.Cut || len(got.Text) > limit || len(got.Text) <= limit-lineBackoff {
		t.Fatalf("lines: cut %v, %d bytes", got.Cut, len(got.Text))
	}

	// The rows are laid out from a prefix, so the table's columns fit the
	// rows shown and the text need not be a prefix of the whole layout.
	if !strings.HasSuffix(got.Text, "},") || !strings.HasPrefix(string(AppendRowJSON(nil, fields, row)), squeeze(got.Text)) {
		t.Errorf("lines: not cut after a whole table row: %q", got.Text[len(got.Text)-20:])
	}
}

func TestCloseJSONPrefix(t *testing.T) {
	long := strings.Repeat("x", 100)
	cases := []struct{ in, want string }{
		{`{"order_id":"1","cust`, `{"order_id":"1"}`}, // in a key
		{`{"a":`, `{}`},                                        // after ':'
		{`{"a":1,`, `{"a":1}`},                                 // after ','
		{`{"a":"x\u00`, `{"a":"x"}`},                           // in a \u escape
		{`{"a":"x\`, `{"a":"x"}`},                              // after a backslash
		{`{"a":"é` + "\xe6\x97", `{"a":"é"}`},                  // in a multibyte rune
		{`{"a":1.5e+`, `{}`},                                   // in a number
		{`{"a":[1.5e+3,`, `{"a":[1.5e+3]}`},                    // after a number
		{`{"a":[`, `{"a":[]}`},                                 // right after '['
		{`{"a":[{"b":true},{"c":nul`, `{"a":[{"b":true},{}]}`}, // in a literal
		{`{"a":{"b":"long value`, `{"a":{"b":"long value"}}`},  // in a value string
		{`{"a":{"b":"v"}}`, `{"a":{"b":"v"}}`},                 // whole
		{`{"k\"":"v`, `{"k\"":"v"}`},                           // escaped quote in a key
		{`{"a":[[],{}],"b":"`, `{"a":[[],{}],"b":""}`},         // empty containers
		{`{"a":"` + long, `{"a":"` + long + `"}`},              // long string
	}

	for _, c := range cases {
		n, cl, ok := closeJSONPrefix([]byte(c.in))
		got := c.in[:n] + string(cl)

		if !ok || got != c.want {
			t.Errorf("%q: got %q ok %v, want %q", c.in, got, ok, c.want)
		}

		if !json.Valid([]byte(got)) {
			t.Errorf("%q: invalid %q", c.in, got)
		}
	}

	for _, bad := range []string{`}}`, `,`, `{"a":1}]`, `:`} {
		if _, _, ok := closeJSONPrefix([]byte(bad)); ok {
			t.Errorf("%q: ok", bad)
		}
	}
}

func FuzzIndentRowJSONLimit(f *testing.F) {
	for _, s := range []string{"", "plain", "q\"\\\n\x01", "日本語 ✓", "😀", `{"a":[1,{"b":null}]}`, "\"\x95\x95\""} {
		for _, limit := range []int{0, 1, 7, 20, 64, 300} {
			f.Add(s, limit)
		}
	}

	f.Fuzz(func(t *testing.T, s string, limit int) {
		if limit < 0 || limit > 1<<16 {
			t.Skip()
		}

		fields := []Field{
			{Name: "id", Type: TypeInt64},
			{Name: "s", Type: TypeString},
			{Name: "j", Type: TypeJSON},
			{Name: "r", Type: TypeStruct, Repeated: true, Fields: []Field{{Name: "s", Type: TypeString}}},
		}
		row := []any{int64(1), s, s, []any{[]any{s}, []any{nil}}}
		// Widths from below MinColumns to past MaxColumns, both clamped.
		cols := MinColumns - 10 + limit%(MaxColumns-MinColumns+20)
		full := string(IndentRowJSON(fields, row, cols))
		compact := string(AppendRowJSON(nil, fields, row))

		for _, slack := range []int{0, 5} {
			checkLimit(t, "fuzz", full, compact, indentRowJSONLimit(fields, row, limit, cols, slack), limit, slack)
		}
	})
}
