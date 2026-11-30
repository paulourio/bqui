package results

import (
	"strings"
	"testing"
)

// oneString is a one-string row whose compact JSON is n bytes.
func oneString(n int) ([]Field, []any) {
	fields := []Field{{Name: "s", Type: TypeString}}
	frame := len(AppendRowJSON(nil, fields, []any{""}))

	return fields, []any{strings.Repeat("x", n-frame)}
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
