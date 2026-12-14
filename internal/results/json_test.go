package results

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

// testCols is the layout width the results tests use.
const testCols = 80

func TestIndentRowJSON(t *testing.T) {
	row := order(1001, "Ana", nil, item("A-1", 2, "x"))
	got := string(IndentRowJSON(ordersFields(), row, testCols))
	want := `{
  "order_id": "1001",
  "customer": {"name": "Ana", "tier": null},
  "items":    [
    { "sku": "A-1", "qty": "2", "tags": ["x"] }
  ]
}`

	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}

	if compact := string(AppendRowJSON(nil, ordersFields(), row)); squeeze(got) != compact {
		t.Fatalf("layout changed more than whitespace:\n%s\nwant\n%s", squeeze(got), compact)
	}
}

func TestAppendRowJSONMatchesConsoleEncoding(t *testing.T) {
	row := order(1001, "Ana", nil, item("A-1", 2, "x"), item("B-7", 1))
	got := string(AppendRowJSON(nil, ordersFields(), row))
	want := `{"order_id":"1001","customer":{"name":"Ana","tier":null},"items":[{"sku":"A-1","qty":"2","tags":["x"]},{"sku":"B-7","qty":"1","tags":[]}]}`

	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}

	if !json.Valid([]byte(got)) {
		t.Fatal("invalid JSON")
	}
}

// TestAppendStringMatchesJSONMarshal verifies our direct JSON string encoder
// matches encoding/json.Marshal byte-for-byte across ASCII control chars,
// HTML-escaped chars, U+2028/U+2029, multibyte UTF-8, and invalid UTF-8.
func TestAppendStringMatchesJSONMarshal(t *testing.T) {
	var allASCII strings.Builder
	for b := range 128 {
		allASCII.WriteByte(byte(b))
	}

	cases := []string{
		"",
		"plain ascii",
		allASCII.String(),
		"line1\nline2\r\t\"quoted\"\\slash",
		"<script>&</script>",
		"sep\u2028and\u2029end",
		"héllo 日本語 🚀",
		"bad\xffutf8\x80\xfeend",
	}

	for _, s := range cases {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}

		got := appendString(nil, s)
		if !bytes.Equal(got, want) {
			t.Errorf("appendString(%q) = %s, want %s", s, got, want)
		}

		if n := stringJSONBytes(s); n != len(want) {
			t.Errorf("stringJSONBytes(%q) = %d, want %d", s, n, len(want))
		}
	}
}

// TestAppendRowJSONLimitAndRowBytes verifies AppendRowJSONLimit aborts cleanly
// at maxBytes (control at exact length, abort 1 byte under) and matches
// rowJSONBytes across all BigQuery scalar types.
func TestAppendRowJSONLimitAndRowBytes(t *testing.T) {
	fields := []Field{
		{Name: "i", Type: TypeInt64},
		{Name: "f", Type: TypeFloat64},
		{Name: "nan", Type: TypeFloat64},
		{Name: "b", Type: TypeBool},
		{Name: "raw", Type: TypeBytes},
		{Name: "ts", Type: TypeTimestamp},
		{Name: "js", Type: TypeJSON},
		{Name: "s", Type: TypeString},
	}
	row := []any{
		int64(42),
		3.5,
		math.NaN(),
		true,
		[]byte("hello world"),
		time.Date(2025, 6, 1, 12, 30, 0, 123456000, time.UTC),
		`{ "a" : [ 1 , "x y" ] }`,
		"abc\n<>&",
	}

	full := AppendRowJSON(nil, fields, row)
	if !json.Valid(full) {
		t.Fatalf("invalid JSON: %s", full)
	}

	if got := RowJSONBytes(fields, row); got != len(full) {
		t.Fatalf("RowJSONBytes = %d, want %d", got, len(full))
	}

	// Control: exact limit succeeds and matches AppendRowJSON byte-for-byte.
	if out, ok := AppendRowJSONLimit(nil, fields, row, len(full)); !ok || !bytes.Equal(out, full) {
		t.Fatalf("at exact limit: ok=%v len=%d want %d", ok, len(out), len(full))
	}

	// One byte under: aborts.
	if out, ok := AppendRowJSONLimit(nil, fields, row, len(full)-1); ok || len(out) > len(full) {
		t.Fatalf("one byte under: ok=%v len=%d", ok, len(out))
	}

	// Oversized string aborts well before materializing the full value.
	bigFields := []Field{{Name: "s", Type: TypeString}}
	bigRow := []any{strings.Repeat("a", 2<<20)}
	if out, ok := AppendRowJSONLimit(nil, bigFields, bigRow, 1024); ok || len(out) > 2048 {
		t.Fatalf("oversized string: ok=%v len=%d", ok, len(out))
	}
}

func TestRowJSONBytesValidUTF8(t *testing.T) {
	fields := []Field{
		{Name: "js", Type: TypeJSON},
		{Name: "s", Type: TypeString},
	}
	cases := []struct {
		name string
		js   string
		s    string
	}{
		{"valid utf8", `{ "a" : "olá" , "b" : [1, 2] }`, "olá"},
		{"single invalid byte", `{"k": "a` + "\xff" + `b"}`, "a\xffb"},
		{"contiguous invalid run", `{"k": "a` + "\x80\x81\x82\xff" + `b"}`, "a\x80\x81b"},
		{"truncated multibyte", `{"k": "` + "\xe2\x82" + `x` + "\xf0\x9f" + `"}`, "x"},
		{"interleaved and escaped", `{"k": "a` + "\xff" + `\"` + "\xfe\xfd" + `é` + "\x80" + `\\` + "\x81" + `"}`, "ok"},
	}

	for _, tc := range cases {
		row := []any{tc.js, tc.s}
		raw := AppendRowJSON(nil, fields, row)
		want := len(bytes.ToValidUTF8(raw, []byte("\uFFFD"))) // raw is valid: its own length

		if got := RowJSONBytes(fields, row); got != want {
			t.Errorf("%s: RowJSONBytes = %d, want %d (raw len %d)", tc.name, got, want, len(raw))
		}
	}
}

// TestAppendRowJSONLimitStopsEarlyOnJSON: a JSON value over maxBytes is
// refused after reading about maxBytes of it, as a STRING value is, not after
// scanning the whole value.
func TestAppendRowJSONLimitStopsEarlyOnJSON(t *testing.T) {
	const size = 32 << 20
	hugeJSON := `{"blob":"` + strings.Repeat("a", size) + `"}`
	hugeStr := strings.Repeat("a", size)

	t0 := time.Now()
	outJSON, okJSON := AppendRowJSONLimit(nil, []Field{{Name: "j", Type: TypeJSON}}, []any{hugeJSON}, 64)
	durJSON := time.Since(t0)

	t1 := time.Now()
	_, okStr := AppendRowJSONLimit(nil, []Field{{Name: "s", Type: TypeString}}, []any{hugeStr}, 64)
	durStr := time.Since(t1)

	if okJSON || okStr {
		t.Fatalf("expected ok=false for 32 MiB values under maxBytes=64, got json=%v str=%v", okJSON, okStr)
	}
	// An early-aborting O(maxBytes) pass takes microseconds; scanning all 32 MiB takes tens of milliseconds.
	if durJSON > 5*time.Millisecond {
		t.Fatalf("AppendRowJSONLimit(TypeJSON, 32 MiB, maxBytes=64) scanned full input in %v (TypeString took %v; out=%q)",
			durJSON, durStr, outJSON)
	}
}
