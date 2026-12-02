package results

import (
	"math"
	"strings"
	"testing"
)

// oneString is a one-string row whose compact JSON is n bytes.
func oneString(n int) ([]Field, []any) {
	fields := []Field{{Name: "s", Type: TypeString}}
	frame := len(AppendRowJSON(nil, fields, []any{""}))

	return fields, []any{strings.Repeat("x", n-frame)}
}

// TestIndentRowJSONReport checks the compact flag follows the input
// bound: laid out at MaxLayoutBytes, compact one byte over.
func TestIndentRowJSONReport(t *testing.T) {
	fields, row := oneString(MaxLayoutBytes)
	if got, compact := IndentRowJSONReport(fields, row, testCols); compact || !strings.Contains(string(got), "\n") {
		t.Errorf("at the bound: compact %v, %.20q", compact, got)
	}

	fields, row = oneString(MaxLayoutBytes + 1)
	if got, compact := IndentRowJSONReport(fields, row, testCols); !compact || string(got) != string(AppendRowJSON(nil, fields, row)) {
		t.Errorf("over the bound: compact %v, %.20q", compact, got)
	}

	fields, row = deepJSON(10_000) // past the output bound
	if _, compact := IndentRowJSONReport(fields, row, testCols); !compact {
		t.Error("past the output bound: not reported compact")
	}
}

func TestIndentRowJSONInputBound(t *testing.T) {
	// Control at the bound: laid out (a long string goes on its own line).
	fields, row := oneString(MaxLayoutBytes)
	if got := IndentRowJSON(fields, row, testCols); !strings.HasPrefix(string(got), "{\n  \"s\": ") {
		t.Errorf("at the bound: %.20q", got)
	}

	// One byte over: compact.
	fields, row = oneString(MaxLayoutBytes + 1)
	if got, want := IndentRowJSON(fields, row, testCols), AppendRowJSON(nil, fields, row); string(got) != string(want) {
		t.Errorf("over the bound: %.20q, want the compact %.20q", got, want)
	}
}

// deepJSON is a JSON-typed row of n nested arrays, each 30 deep: every
// level past the inline limit takes two lines of up to Width/2 spaces,
// 27.7 times the input at 80 columns.
func deepJSON(n int) ([]Field, []any) {
	one := strings.Repeat("[", 30) + "1" + strings.Repeat("]", 30)

	return []Field{{Name: "j", Type: TypeJSON}}, []any{"[" + strings.Repeat(one+",", n-1) + one + "]"}
}

func TestIndentRowJSONOutputBound(t *testing.T) {
	// Control: 1,000 nests (62 KB) expand to 1.7 MB, within 16 times
	// plus 1 MiB (2 MB).
	fields, row := deepJSON(1_000)
	if got := IndentRowJSON(fields, row, testCols); !strings.Contains(string(got), "\n") {
		t.Errorf("under the bound: not laid out")
	}

	// 10,000 nests (620 KB) would expand to 17 MB, past 10.9 MB: compact.
	fields, row = deepJSON(10_000)
	if got, want := IndentRowJSON(fields, row, testCols), AppendRowJSON(nil, fields, row); string(got) != string(want) {
		t.Errorf("over the bound: %d bytes laid out, want the compact %d", len(got), len(want))
	}
}

func TestIndentRowJSONColumns(t *testing.T) {
	// A 46-byte inline object: one line at 60 columns, expanded at 40.
	fields := []Field{{Name: "a", Type: TypeString}, {Name: "b", Type: TypeString}}
	row := []any{"0123456789", "0123456789abcdef"}

	if got := string(IndentRowJSON(fields, row, 60)); strings.Contains(got, "\n") {
		t.Errorf("60 columns: %q", got)
	}

	if got := string(IndentRowJSON(fields, row, 40)); !strings.Contains(got, "\n") {
		t.Errorf("40 columns: %q", got)
	}

	// Widths outside the bounds are clamped, never rejected.
	fx := indentFixtures()[0]
	for _, c := range []struct{ cols, want int }{{0, MinColumns}, {-5, MinColumns}, {1 << 30, MaxColumns}} {
		if got, want := IndentRowJSON(fx.fields, fx.row, c.cols), IndentRowJSON(fx.fields, fx.row, c.want); string(got) != string(want) {
			t.Errorf("%d columns: differs from %d", c.cols, c.want)
		}
	}
}

// TestIndentRowJSONSplitsRecordArrays checks that at the default width a
// REPEATED RECORD whose records have two fields puts one record per line,
// while one-field records and scalar arrays stay on one line.
func TestIndentRowJSONSplitsRecordArrays(t *testing.T) {
	point := []Field{{Name: "x", Type: TypeInt64}, {Name: "y", Type: TypeInt64}}
	fields := []Field{
		{Name: "points", Type: TypeStruct, Repeated: true, Fields: point},
		{Name: "ids", Type: TypeStruct, Repeated: true, Fields: point[:1]},
		{Name: "tags", Type: TypeString, Repeated: true},
	}
	row := []any{
		[]any{[]any{int64(1), int64(2)}, []any{int64(3), int64(4)}},
		[]any{[]any{int64(5)}, []any{int64(6)}},
		[]any{"new", "promo"},
	}

	got := string(IndentRowJSON(fields, row, DefaultColumns))

	// INT64 values are JSON strings, as BigQuery writes them.
	for _, want := range []string{
		"\n    {\"x\": \"1\", \"y\": \"2\"},\n    {\"x\": \"3\", \"y\": \"4\"}\n", // split: two fields
		`[ {"x": "5"}, {"x": "6"} ]`, // one field: inline
		`["new", "promo"]`,           // scalars: inline
	} {
		if !strings.Contains(got, want) {
			t.Errorf("layout lacks %q:\n%s", want, got)
		}
	}
}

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

// squeeze drops the whitespace outside strings from JSON.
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
		case !inStr && (c == ' ' || c == '\t' || c == '\n' || c == '\r'):
			continue
		}

		b.WriteByte(c)
	}

	return b.String()
}

// The layout changes only whitespace, at every width.
func TestIndentRowJSONOnlyWhitespace(t *testing.T) {
	for _, fx := range indentFixtures() {
		compact := string(AppendRowJSON(nil, fx.fields, fx.row))

		for _, cols := range []int{MinColumns, testCols, DefaultColumns, MaxColumns} {
			if got := string(IndentRowJSON(fx.fields, fx.row, cols)); squeeze(got) != compact {
				t.Errorf("%s at %d columns: values differ from the compact encoding:\n%s", fx.name, cols, got)
			}
		}
	}
}

func FuzzIndentRowJSON(f *testing.F) {
	for _, s := range []string{"", "plain", "q\"\\\n\x01", "日本語 ✓", "😀", `{"a":[1,{"b":null}]}`, "\"\x95\x95\""} {
		for _, cols := range []int{0, MinColumns, testCols, MaxColumns + 1} {
			f.Add(s, cols)
		}
	}

	f.Fuzz(func(t *testing.T, s string, cols int) {
		fields := []Field{
			{Name: "id", Type: TypeInt64},
			{Name: "s", Type: TypeString},
			{Name: "j", Type: TypeJSON},
			{Name: "r", Type: TypeStruct, Repeated: true, Fields: []Field{{Name: "s", Type: TypeString}}},
		}
		row := []any{int64(1), s, s, []any{[]any{s}, []any{nil}}}

		compact := string(AppendRowJSON(nil, fields, row))
		if got := string(IndentRowJSON(fields, row, cols)); squeeze(got) != compact {
			t.Fatalf("%d columns: values differ from the compact encoding:\n%s\nwant\n%s", cols, got, compact)
		}
	})
}
