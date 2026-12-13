package results

import (
	"bytes"
	"testing"
	"unicode/utf8"
)

// TestTypeJSONInvalidUTF8: a JSON value with invalid UTF-8 is written
// with U+FFFD per bad byte, RowJSONBytes counts exactly what is written,
// and the byte limit holds at the replaced length; a valid value is
// unchanged (control).
func TestTypeJSONInvalidUTF8(t *testing.T) {
	fields := []Field{{Name: "j", Type: TypeJSON}}

	for _, c := range []struct{ in, want string }{
		{"{\"k\": \"a\xff\xfeb\"}", "{\"j\":{\"k\":\"a��b\"}}"},
		{"[\"\xe2\x82\", \"x\"]", "{\"j\":[\"��\",\"x\"]}"},
		{`{"k": "olá"}`, `{"j":{"k":"olá"}}`},
	} {
		row := []any{c.in}

		full := AppendRowJSON(nil, fields, row)
		if string(full) != c.want || !utf8.Valid(full) {
			t.Errorf("AppendRowJSON(%q) = %q, want %q", c.in, full, c.want)
		}

		if n := RowJSONBytes(fields, row); n != len(full) {
			t.Errorf("%q: RowJSONBytes = %d, written %d", c.in, n, len(full))
		}

		if out, ok := AppendRowJSONLimit(nil, fields, row, len(full)); !ok || !bytes.Equal(out, full) {
			t.Errorf("%q: at the exact limit ok=%v %q", c.in, ok, out)
		}

		if _, ok := AppendRowJSONLimit(nil, fields, row, len(full)-1); ok {
			t.Errorf("%q: one byte under the limit fits", c.in)
		}
	}
}
