package bq

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"
)

// The reference for the raw JSON decoder is the old path: encoding/json
// into []*bigquery.TableRow, then DecodeRows.

type refOutcome struct {
	rows      [][]any
	err       error
	unmarshal bool // err came from encoding/json
	panicked  bool // DecodeRows panicked (null row or top-level cell)
}

func reference(fields []*bigquery.TableFieldSchema, raw []byte) (out refOutcome) {
	defer func() {
		if recover() != nil {
			out = refOutcome{panicked: true}
		}
	}()

	var rows []*bigquery.TableRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return refOutcome{err: err, unmarshal: true}
	}

	decoded, err := DecodeRows(fields, rows)

	return refOutcome{rows: decoded, err: err}
}

// sameValue is strict equality: identical dynamic types, nil distinct from
// empty slices, NaN equal to NaN, times equal and in UTC.
func sameValue(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case []any:
		y, ok := b.([]any)

		return ok && sameSlice(x, y)
	case []byte:
		y, ok := b.([]byte)

		return ok && (x == nil) == (y == nil) && bytes.Equal(x, y)
	case float64:
		y, ok := b.(float64)

		return ok && (math.IsNaN(x) && math.IsNaN(y) || x == y && math.Signbit(x) == math.Signbit(y))
	case time.Time:
		y, ok := b.(time.Time)

		return ok && x.Equal(y) && x.Location() == time.UTC && y.Location() == time.UTC
	case int64, bool, string:
		return a == b
	default:
		return false
	}
}

func sameSlice(x, y []any) bool {
	if (x == nil) != (y == nil) || len(x) != len(y) {
		return false
	}

	for i := range x {
		if !sameValue(x[i], y[i]) {
			return false
		}
	}

	return true
}

func sameRows(x, y [][]any) bool {
	if (x == nil) != (y == nil) || len(x) != len(y) {
		return false
	}

	for i := range x {
		if !sameSlice(x[i], y[i]) {
			return false
		}
	}

	return true
}

// diffOutcome compares the raw decoder with the reference on raw; "" means
// they agree.
func diffOutcome(fields []*bigquery.TableFieldSchema, raw []byte) string {
	got, err := DecodeRowsJSON(fields, raw)
	ref := reference(fields, raw)

	switch {
	case ref.panicked:
		if err == nil {
			return "reference panics (null row or cell) but the raw decoder succeeded"
		}
	case ref.unmarshal:
		if err == nil {
			return fmt.Sprintf("reference unmarshal fails (%v) but the raw decoder succeeded", ref.err)
		}
	case ref.err != nil:
		if err == nil || err.Error() != ref.err.Error() || errors.Is(err, ErrBadRow) != errors.Is(ref.err, ErrBadRow) {
			return fmt.Sprintf("error = %v, reference %v", err, ref.err)
		}
	case err != nil:
		return fmt.Sprintf("error %v, reference decodes %d rows", err, len(ref.rows))
	case !sameRows(got, ref.rows):
		return fmt.Sprintf("rows = %#v\nreference %#v", got, ref.rows)
	}

	return ""
}

func checkSame(t *testing.T, fields []*bigquery.TableFieldSchema, raw []byte) {
	t.Helper()

	if d := diffOutcome(fields, raw); d != "" {
		t.Errorf("%s\ninput: %.400s", d, raw)
	}
}

func TestDecodeRowsJSONFixture(t *testing.T) {
	raw := []byte("[" + rowJSON + "," + rowJSON + "]")
	checkSame(t, nestedSchema(), raw)

	rows, err := DecodeRowsJSON(nestedSchema(), raw)
	if err != nil || len(rows) != 2 || !sameSlice(rows[0], decodeFixture(t)) {
		t.Fatalf("rows = %#v, %v", rows, err)
	}
}

func TestDecodeRowsJSONEmpty(t *testing.T) {
	for _, raw := range []string{"", "  ", "null", "[]", " [ ] "} {
		rows, err := DecodeRowsJSON(nestedSchema(), []byte(raw))
		if err != nil || rows == nil || len(rows) != 0 {
			t.Errorf("%q: rows = %#v, %v", raw, rows, err)
		}
	}
}

// scalarSchema has one field of every scalar type, plus RANGEs.
func scalarSchema() []*bigquery.TableFieldSchema {
	types := []string{
		"INTEGER", "INT64", "FLOAT", "FLOAT64", "BOOLEAN", "BOOL", "BYTES", "TIMESTAMP", "STRING",
		"NUMERIC", "BIGNUMERIC", "DATE", "TIME", "DATETIME", "GEOGRAPHY", "JSON", "INTERVAL",
	}

	fields := make([]*bigquery.TableFieldSchema, 0, len(types)+2)
	for i, typ := range types {
		fields = append(fields, &bigquery.TableFieldSchema{Name: fmt.Sprintf("c%d", i), Type: typ})
	}

	return append(fields,
		&bigquery.TableFieldSchema{Name: "rts", Type: "RANGE", RangeElementType: &bigquery.TableFieldSchemaRangeElementType{Type: "TIMESTAMP"}},
		&bigquery.TableFieldSchema{Name: "rd", Type: "RANGE", RangeElementType: &bigquery.TableFieldSchemaRangeElementType{Type: "DATE"}},
	)
}

// decodeCorpus returns a valid nestedSchema row and named rows covering
// the quirks and errors of the reference.
func decodeCorpus() (baseRow string, cases map[string]string) {
	cell := func(v string) string { return `{"v":` + v + `}` }
	row := func(cells ...string) string { return `{"f":[` + strings.Join(cells, ",") + `]}` }
	base := []string{
		cell(`"1"`), cell(`"1.5"`), cell(`"true"`), cell(`"AQID"`), cell(`"1704067200000000"`),
		cell(`"1.0"`), cell(`"{}"`), cell(`{"f":[{"v":"a"},{"v":"b"}]}`), cell(`[]`),
	}
	with := func(i int, c string) string {
		cells := append([]string(nil), base...)
		cells[i] = c

		return row(cells...)
	}

	cases = map[string]string{
		"base":                      row(base...),
		"upper F and V":             strings.Replace(strings.Replace(row(base...), `"f"`, `"F"`, 1), `{"v":"1"}`, `{"V":"1"}`, 1),
		"duplicate f":               `{"f":[` + strings.Join(base, ",") + `],"f":[` + strings.Join(base, ",") + `]}`,
		"duplicate f shorter":       `{"f":[` + strings.Join(base, ",") + `],"f":[{}]}`,
		"duplicate v":               with(0, `{"v":"x","v":"2"}`),
		"duplicate v and V":         with(0, `{"v":"2","V":"3"}`),
		"missing v":                 with(0, `{}`),
		"missing v repeated":        with(8, `{}`),
		"extra keys":                `{"x":{"f":[1,2]},"f":[` + strings.Join(base, ",") + `],"y":[[{}]]}`,
		"extra cell keys":           with(0, `{"a":{"v":1},"v":"2","b":null}`),
		"escaped key":               `{"\u0066":[` + strings.Join(base, ",") + `]}`,
		"escaped v":                 with(0, `{"\u0076":"9"}`),
		"nested upper V":            with(7, `{"v":{"f":[{"V":"a"},{"v":"b"}]}}`),
		"nested upper F":            with(7, `{"v":{"F":[{"v":"a"},{"v":"b"}]}}`),
		"nested dup v":              with(7, `{"v":{"f":[{"v":"a","v":"z"},{"v":"b"}]}}`),
		"nested bare values":        with(7, `{"v":{"f":["a",null]}}`),
		"nested extra":              with(7, `{"v":{"f":[{"v":"a","q":1e400},{"v":"b"}]}}`),
		"nested huge number ok":     with(7, `{"v":{"f":[{"v":"a","q":1e300},{"v":"b"}]}}`),
		"top extra huge number":     `{"q":1e400,"f":[` + strings.Join(base, ",") + `]}`,
		"record f null":             with(7, `{"v":{"f":null}}`),
		"record f string":           with(7, `{"v":{"f":"x"}}`),
		"record missing f":          with(7, `{"v":{}}`),
		"record too few":            with(7, `{"v":{"f":[{"v":"a"}]}}`),
		"record too many":           with(7, `{"v":{"f":[{"v":"a"},{"v":"b"},{"v":"c"}]}}`),
		"record is string":          with(7, `{"v":"x"}`),
		"repeated null":             with(8, `{"v":null}`),
		"repeated string":           with(8, `{"v":"x"}`),
		"repeated object":           with(8, `{"v":{}}`),
		"repeated items no v":       with(8, `{"v":[{"f":[{"v":"a"},{"v":[]}]}]}`),
		"repeated item null":        with(8, `{"v":[null,{"v":null}]}`),
		"repeated item bare":        with(8, `{"v":[{"f":[{"v":"a"},{"v":["t",{"v":"u"},null]}]}]}`),
		"tags null":                 with(8, `{"v":[{"v":{"f":[{"v":"a"},{"v":null}]}}]}`),
		"number for INT64":          with(0, `{"v":1}`),
		"object for INT64":          with(0, `{"v":{}}`),
		"array for INT64":           with(0, `{"v":[]}`),
		"bool for BOOL":             with(2, `{"v":true}`),
		"bad INT64":                 with(0, `{"v":"9223372036854775808"}`),
		"bad BOOL":                  with(2, `{"v":"yes"}`),
		"bad BYTES":                 with(3, `{"v":"!!"}`),
		"bad TIMESTAMP":             with(4, `{"v":"NaN"}`),
		"too few cells":             row(base[:3]...),
		"too many cells":            row(append(append([]string(nil), base...), cell(`"x"`))...),
		"missing f":                 `{}`,
		"f null":                    `{"f":null}`,
		"f string":                  `{"f":"x"}`,
		"f object":                  `{"f":{}}`,
		"null row":                  `null`,
		"null cell":                 with(0, `null`),
		"string cell":               with(0, `"1"`),
		"row is array":              `[]`,
		"row is string":             `"x"`,
		"escapes":                   with(7, `{"v":{"f":[{"v":"a\"]},{\\"},{"v":"\u00e9\ud83d\ude00\t"}]}}`),
		"lone surrogate":            with(7, `{"v":{"f":[{"v":"\ud800x"},{"v":"\udc00"}]}}`),
		"invalid utf8":              with(7, "{\"v\":{\"f\":[{\"v\":\"a\xff\xfeb\"},{\"v\":\"\xc3\"}]}}"),
		"non-ascii":                 with(7, `{"v":{"f":[{"v":"ação"},{"v":"日本"}]}}`),
		"whitespace":                strings.ReplaceAll(row(base...), ",", " \n\t,\r "),
		"timestamp float":           with(4, `{"v":"1704067200.123456"}`),
		"timestamp exp":             with(4, `{"v":"1.7e9"}`),
		"timestamp overflow":        with(4, `{"v":"1e400"}`),
		"json with escapes":         with(6, `{"v":"{\"a\":\"\\n\"}"}`),
		"empty strings":             with(7, `{"v":{"f":[{"v":""},{"v":""}]}}`),
		"control char in string":    with(7, "{\"v\":{\"f\":[{\"v\":\"a\x01\"},{\"v\":\"b\"}]}}"),
		"truncated":                 row(base...)[:40],
		"garbage":                   `{"f":[{"v":"1"},,]}`,
		"trailing comma":            row(base...) + `,`,
		"deep unknown":              `{"x":` + strings.Repeat("[", 200) + strings.Repeat("]", 200) + `,"f":[` + strings.Join(base, ",") + `]}`,
		"too deep unknown":          `{"x":` + strings.Repeat("[", 10001) + strings.Repeat("]", 10001) + `,"f":[` + strings.Join(base, ",") + `]}`,
		"null float in repeated":    with(8, `{"v":[{"v":{"f":[{"v":null},{"v":[{"v":null}]}]}}]}`),
		"repeated item obj for v":   with(8, `{"v":[{"v":{"f":[{"v":"a"},{"v":[{"v":{}}]}]}}]}`),
		"repeated item array for v": with(8, `{"v":[{"v":{"f":[{"v":"a"},{"v":[[]]}]}}]}`),
	}

	return row(base...), cases
}

// TestDecodeRowsJSONCorpus covers quirks and errors of the reference on
// nestedSchema rows; every case must match it exactly.
func TestDecodeRowsJSONCorpus(t *testing.T) {
	base, cases := decodeCorpus()

	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			checkSame(t, nestedSchema(), []byte("["+r+"]"))
			checkSame(t, nestedSchema(), []byte("["+base+","+r+"]"))
		})
	}
}

// TestDecodeRowsJSONNullsAreErrors pins the one intended difference: the
// reference panics on a null row or top-level cell.
func TestDecodeRowsJSONNullsAreErrors(t *testing.T) {
	fields := []*bigquery.TableFieldSchema{{Name: "a", Type: "STRING"}}

	for _, raw := range []string{`[null]`, `[{"f":[null]}]`} {
		if _, err := DecodeRowsJSON(fields, []byte(raw)); !errors.Is(err, ErrBadRow) {
			t.Errorf("%s: err = %v, want ErrBadRow", raw, err)
		}
	}
}

func TestDecodeRowsJSONScalars(t *testing.T) {
	values := map[string][]string{
		"INTEGER":    {`"0"`, `"-9223372036854775808"`, `"9223372036854775807"`, `"9223372036854775808"`, `"-9223372036854775809"`, `"1.0"`, `""`},
		"FLOAT":      {`"NaN"`, `"Infinity"`, `"-Infinity"`, `"1e-320"`, `"-0"`, `"1.5"`, `"x"`, `"1e400"`},
		"BOOLEAN":    {`"TRUE"`, `"false"`, `"True"`, `"yes"`, `"1"`},
		"BYTES":      {`""`, `"AQID"`, `"AQI="`, `"AQ"`, `"!"`},
		"TIMESTAMP":  {`"1704067200000000"`, `"-1"`, `"1704067200.123456"`, `"1.7e9"`, `"NaN"`, `"1e400"`, `"Infinity"`, `"9223372036854775807"`, `"x"`},
		"NUMERIC":    {`"-0.000000001"`, `"12.500000000"`},
		"BIGNUMERIC": {`"` + strings.Repeat("9", 77) + `"`},
		"STRING":     {`""`, `"\u0000"`, `"\"\\/\b\f\n\r\t"`, `"\ud83d\ude00"`, `"\ud83d"`, `"\ude00\ud83d"`},
		"RANGE":      {`"[1704067200000000, UNBOUNDED)"`, `"[UNBOUNDED, 1704067200000000)"`, `"[x, y)"`, `"[1704067200000000,1)"`, `"1704067200000000"`, `"[1, 2]"`},
	}

	for typ, vals := range values {
		fields := []*bigquery.TableFieldSchema{{Name: "a", Type: typ}, {Name: "r", Type: typ, Mode: "REPEATED"}}
		if typ == "RANGE" {
			for _, f := range fields {
				f.RangeElementType = &bigquery.TableFieldSchemaRangeElementType{Type: "TIMESTAMP"}
			}
		}

		for _, v := range vals {
			checkSame(t, fields, []byte(`[{"f":[{"v":`+v+`},{"v":[{"v":`+v+`},`+v+`]}]}]`))
		}
	}
}

func TestDecodeRowsJSONLargeStrings(t *testing.T) {
	fields := []*bigquery.TableFieldSchema{{Name: "s", Type: "STRING"}, {Name: "j", Type: "JSON"}}

	for _, n := range []int{1 << 20, 8 << 20} {
		plain := strings.Repeat("abcdefgh", n/8)
		escaped := strings.Repeat(`a\"b\\`, n/6)
		checkSame(t, fields, []byte(`[{"f":[{"v":"`+plain+`"},{"v":"`+escaped+`"}]}]`))
	}
}

func TestDecodeRowsJSONWideRow(t *testing.T) {
	fields := make([]*bigquery.TableFieldSchema, 1000)
	cells := make([]string, len(fields))

	for i := range fields {
		fields[i] = &bigquery.TableFieldSchema{Name: "c" + strconv.Itoa(i), Type: []string{"INTEGER", "STRING", "FLOAT"}[i%3]}
		cells[i] = `{"v":"` + strconv.Itoa(i) + `"}`
	}

	checkSame(t, fields, []byte(`[{"f":[`+strings.Join(cells, ",")+`]}]`))
}

// --- Generated schemas and rows, encoded by hand so the test controls
// every byte (whitespace, escapes, key case, extra keys, duplicates).

var genTypes = []string{
	"INTEGER", "INT64", "FLOAT", "FLOAT64", "BOOLEAN", "BOOL", "BYTES", "TIMESTAMP", "STRING", "NUMERIC",
	"BIGNUMERIC", "DATE", "TIME", "DATETIME", "GEOGRAPHY", "JSON", "INTERVAL", "RANGE", "RANGE",
}

func genSchema(rng *rand.Rand, depth, width int) []*bigquery.TableFieldSchema {
	n := 1 + rng.IntN(width)
	fields := make([]*bigquery.TableFieldSchema, n)

	for i := range fields {
		f := &bigquery.TableFieldSchema{Name: fmt.Sprintf("f%d_%d", depth, i), Mode: []string{"", "NULLABLE", "REQUIRED", "REPEATED"}[rng.IntN(4)]}

		if depth > 0 && rng.IntN(3) == 0 {
			f.Type = []string{"RECORD", "STRUCT"}[rng.IntN(2)]
			f.Fields = genSchema(rng, depth-1, width)
		} else {
			f.Type = genTypes[rng.IntN(len(genTypes))]
			if f.Type == "RANGE" {
				f.RangeElementType = &bigquery.TableFieldSchemaRangeElementType{Type: []string{"TIMESTAMP", "DATE"}[rng.IntN(2)]}
			}
		}

		fields[i] = f
	}

	return fields
}

// deepSchema is a chain of RECORDs depth levels deep.
func deepSchema(depth int) []*bigquery.TableFieldSchema {
	f := []*bigquery.TableFieldSchema{{Name: "leaf", Type: "STRING"}}
	for i := range depth {
		f = []*bigquery.TableFieldSchema{{Name: "r" + strconv.Itoa(i), Type: "RECORD", Mode: []string{"", "REPEATED"}[i%2], Fields: f}}
	}

	return f
}

var scalarSamples = map[string][]string{
	"INTEGER":   {"0", "-42", "9223372036854775807", "-9223372036854775808", "9223372036854775808", "1.5"},
	"FLOAT":     {"1.25", "NaN", "Infinity", "-Infinity", "1e-320", "-0", "x"},
	"BOOLEAN":   {"true", "FALSE", "True", "yes"},
	"BYTES":     {"", "AQID", "aGVsbG8=", "!!"},
	"TIMESTAMP": {"1704067200000000", "-1", "1704067200.123456", "1.7e9", "NaN", "1e400"},
	"RANGE":     {"[1704067200000000, UNBOUNDED)", "[UNBOUNDED, 1704067200000000)", "[x, y)", "[1, 2]"},
	"":          {"", "plain", "quote \" back \\ ]}{,:", "ação 日本 😀", "\xed\xa0\x80", "tab\tnl\n", "\x00ctl", "a\xffb", "12.500000000", "{\"k\": [1, 2]}"},
}

func sampleScalar(rng *rand.Rand, typ string) string {
	key := map[string]string{
		"INT64": "INTEGER", "FLOAT64": "FLOAT", "BOOL": "BOOLEAN", "INTEGER": "INTEGER", "FLOAT": "FLOAT",
		"BOOLEAN": "BOOLEAN", "BYTES": "BYTES", "TIMESTAMP": "TIMESTAMP", "RANGE": "RANGE",
	}[typ]

	s := scalarSamples[key]
	if rng.IntN(8) == 0 { // occasionally a value of another type
		s = scalarSamples[""]
	}

	return s[rng.IntN(len(s))]
}

type rowWriter struct {
	rng *rand.Rand
	b   strings.Builder
}

func (w *rowWriter) ws() {
	if w.rng.IntN(4) == 0 {
		w.b.WriteString([]string{" ", "\n", "\t ", "\r\n  "}[w.rng.IntN(4)])
	}
}

func (w *rowWriter) lit(s string) {
	w.ws()
	w.b.WriteString(s)
	w.ws()
}

// str writes s as a JSON string with random (valid) escaping. Invalid
// UTF-8 and lone surrogates pass through raw or escaped.
func (w *rowWriter) str(s string) {
	w.ws()
	w.b.WriteByte('"')

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])

		switch {
		case r == utf8.RuneError && size == 1:
			if w.rng.IntN(2) == 0 {
				w.b.WriteString(`\ud800`) // a lone surrogate instead
			} else {
				w.b.WriteByte(s[i])
			}
		case r == '"' || r == '\\':
			w.b.WriteString(`\` + string(r))
		case r < 0x20 || w.rng.IntN(10) == 0 && r < 0x10000:
			fmt.Fprintf(&w.b, `\u%04x`, r)
		case r >= 0x10000 && w.rng.IntN(3) == 0:
			r1, r2 := utf16Pair(r)
			fmt.Fprintf(&w.b, `\u%04x\u%04x`, r1, r2)
		default:
			w.b.WriteString(s[i : i+size])
		}

		i += size
	}

	w.b.WriteByte('"')
	w.ws()
}

func utf16Pair(r rune) (rune, rune) {
	r -= 0x10000

	return 0xd800 + r>>10&0x3ff, 0xdc00 + r&0x3ff
}

// key writes an object key: occasionally upper-cased, escaped, and
// sometimes preceded by an unknown key.
func (w *rowWriter) key(k string) {
	if w.rng.IntN(12) == 0 {
		w.str("extra")
		w.lit(":")
		w.lit(`{"v":[1,{"f":null}],"x":1e300}`)
		w.lit(",")
	}

	switch w.rng.IntN(16) {
	case 0:
		k = strings.ToUpper(k)
	case 1:
		fmt.Fprintf(&w.b, `"\u%04x"`, k[0])
		w.lit(":")

		return
	}

	w.str(k)
	w.lit(":")
}

// cell writes {"v": value} (sometimes without "v", or with a duplicate).
func (w *rowWriter) cell(value func()) {
	w.lit("{")

	switch w.rng.IntN(30) {
	case 0: // missing "v"
	case 1: // duplicate "v"
		w.key("v")
		w.lit(`"dup"`)
		w.lit(",")
		w.key("v")
		value()
	default:
		w.key("v")
		value()
	}

	w.lit("}")
}

func (w *rowWriter) field(f *bigquery.TableFieldSchema) {
	if f.Mode != "REPEATED" {
		w.value(f)

		return
	}

	switch w.rng.IntN(6) {
	case 0:
		w.lit("null")

		return
	case 1:
		w.lit("[]")

		return
	}

	w.lit("[")

	for i := range 1 + w.rng.IntN(3) {
		if i > 0 {
			w.lit(",")
		}

		if w.rng.IntN(10) == 0 {
			w.value(f) // a bare item

			continue
		}

		w.cell(func() { w.value(f) })
	}

	w.lit("]")
}

func (w *rowWriter) value(f *bigquery.TableFieldSchema) {
	if w.rng.IntN(8) == 0 {
		w.lit("null")

		return
	}

	if isRecord(f.Type) {
		w.lit("{")
		w.key("f")
		w.cells(f.Fields)
		w.lit("}")

		return
	}

	w.str(sampleScalar(w.rng, f.Type))
}

func (w *rowWriter) cells(fields []*bigquery.TableFieldSchema) {
	w.lit("[")

	for i, f := range fields {
		if i > 0 {
			w.lit(",")
		}

		w.cell(func() { w.field(f) })
	}

	w.lit("]")
}

func (w *rowWriter) rows(fields []*bigquery.TableFieldSchema, n int) []byte {
	w.b.Reset()
	w.lit("[")

	for i := range n {
		if i > 0 {
			w.lit(",")
		}

		w.lit("{")
		w.key("f")
		w.cells(fields)
		w.lit("}")
	}

	w.lit("]")

	return []byte(w.b.String())
}

func TestDecodeRowsJSONGenerated(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	w := &rowWriter{rng: rng}

	schemas := [][]*bigquery.TableFieldSchema{nestedSchema(), scalarSchema(), deepSchema(15)}
	for range 60 {
		schemas = append(schemas, genSchema(rng, rng.IntN(7), 6))
	}

	fast := 0

	for si, fields := range schemas {
		for range 40 {
			raw := w.rows(fields, 1+rng.IntN(4))
			if d := diffOutcome(fields, raw); d != "" {
				t.Fatalf("schema %d: %s\ninput: %.600s", si, d, raw)
			}

			if _, err := DecodeRowsJSON(fields, raw); err == nil {
				fast++
			}
		}
	}

	// The generator must mostly produce decodable rows, or the fast path
	// goes untested.
	if total := len(schemas) * 40; fast < total/4 {
		t.Errorf("only %d of %d generated inputs decode", fast, total)
	}
}

func TestSplitRows(t *testing.T) {
	fields := nestedSchema()
	one := strings.ReplaceAll(rowJSON, "\n", "")
	tricky := `{"f":[{"v":"1"},{"v":"NaN"},{"v":"true"},{"v":"AQID"},{"v":"1"},{"v":"1"},` +
		`{"v":"\"],{\\\""},{"v":{"f":[{"v":"]},"},{"v":"\\"}]}},{"v":[]}]}`

	for _, n := range []int{0, 1, 4, 5, 9, 25} {
		rows := make([]string, n)
		for i := range rows {
			rows[i] = []string{one, tricky}[i%2]
		}

		raw := []byte("[ " + strings.Join(rows, " ,\n ") + " ]")
		want, err := DecodeRowsJSON(fields, raw)
		if err != nil {
			t.Fatal(err)
		}

		for _, c := range []struct{ rows, bytes int }{{4, 1 << 20}, {1, 1 << 20}, {100, 1}, {3, 2 * len(one)}} {
			chunks, total, err := SplitRows(raw, c.rows, c.bytes)
			if err != nil || total != n {
				t.Fatalf("n=%d %+v: total %d, %v", n, c, total, err)
			}

			var got [][]any

			for _, ch := range chunks {
				part, err := DecodeRowsJSON(fields, ch)
				if err != nil {
					t.Fatalf("chunk %s: %v", ch, err)
				}

				if len(part) == 0 || len(part) > c.rows || len(part) > 1 && len(ch) > c.bytes {
					t.Errorf("n=%d %+v: chunk of %d rows, %d bytes", n, c, len(part), len(ch))
				}

				got = append(got, part...)
			}

			if got == nil {
				got = [][]any{}
			}

			if !sameRows(got, want) {
				t.Errorf("n=%d %+v: split rows differ", n, c)
			}
		}
	}
}

func TestSplitRowsEmptyAndInvalid(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", " [ ] "} {
		if chunks, n, err := SplitRows([]byte(raw), 10, 100); err != nil || n != 0 || len(chunks) != 0 {
			t.Errorf("%q: %d chunks, %d rows, %v", raw, len(chunks), n, err)
		}
	}

	for _, raw := range []string{"{}", "[1,]", "[1", `["x]`, "[1] 2", "[,1]"} {
		if _, _, err := SplitRows([]byte(raw), 10, 100); err == nil {
			t.Errorf("%q: no error", raw)
		}
	}
}

// TestDecodedValuesDoNotAliasInput checks decoded values (interned short
// strings, long strings, escaped strings, bytes) and split chunks own
// their memory: overwriting the input afterwards must not change them.
// Values aliasing a spill read buffer would pin it, and would change if
// buffers were ever reused.
func TestDecodedValuesDoNotAliasInput(t *testing.T) {
	fields := []*bigquery.TableFieldSchema{
		{Name: "short", Type: "STRING"},
		{Name: "long", Type: "STRING"},
		{Name: "esc", Type: "STRING"},
		{Name: "num", Type: "NUMERIC"},
		{Name: "tags", Type: "STRING", Mode: "REPEATED"},
		{Name: "rec", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{{Name: "s", Type: "STRING"}}},
	}
	row := `{"f":[{"v":"short"},{"v":"a string longer than the sixteen-byte intern limit"},` +
		`{"v":"q\"uote"},{"v":"12.5"},{"v":[{"v":"tag"},{"v":"tag"}]},{"v":{"f":[{"v":"nested"}]}}]}`
	pristine := []byte("[" + row + "," + row + "]")

	want, err := DecodeRowsJSON(fields, pristine)
	if err != nil {
		t.Fatal(err)
	}

	buf := bytes.Clone(pristine)

	got, err := DecodeRowsJSON(fields, buf)
	if err != nil {
		t.Fatal(err)
	}

	chunks, _, err := SplitRows(buf, 1, 1<<20)
	if err != nil {
		t.Fatal(err)
	}

	for i := range buf {
		buf[i] = 'Z'
	}

	if !sameRows(got, want) {
		t.Errorf("decoded values changed with their input:\n%#v\nwant %#v", got, want)
	}

	for i, c := range chunks {
		part, err := DecodeRowsJSON(fields, c)
		if err != nil || !sameRows(part, want[i:i+1]) {
			t.Errorf("chunk %d changed with its input: %q, %v", i, c, err)
		}
	}
}

func TestEncodeRowsRoundTrip(t *testing.T) {
	var row bigquery.TableRow
	if err := json.Unmarshal([]byte(rowJSON), &row); err != nil {
		t.Fatal(err)
	}

	raw, err := EncodeRows([]*bigquery.TableRow{&row, {F: []*bigquery.TableCell{{}}}})
	if err != nil {
		t.Fatal(err)
	}

	checkSame(t, nestedSchema(), raw)
}

func FuzzDecodeRowsJSON(f *testing.F) {
	f.Add([]byte("[" + rowJSON + "]"))
	f.Add([]byte(`[{"f":[{"v":"1"}]},null,{"F":[{"V":null}]}]`))
	f.Add([]byte(`[{"f":[{"v":{"f":[{"v":"\ud800"},{"v":[{"v":"a"},"b",null]}]}}],"x":1e400}]`))
	f.Add([]byte(`[{"f":[{"v":"1","v":"2"}]}]`))
	f.Add([]byte(`null`))

	rng := rand.New(rand.NewPCG(3, 5))
	w := &rowWriter{rng: rng}

	for range 20 {
		f.Add(w.rows(nestedSchema(), 2))
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, fields := range [][]*bigquery.TableFieldSchema{nestedSchema(), {{Name: "a", Type: "STRING"}}} {
			_, _ = DecodeRowsJSON(fields, raw) // must not panic
			_, _, _ = SplitRows(raw, 2, 64)

			if !json.Valid(raw) {
				continue
			}

			if d := diffOutcome(fields, raw); d != "" {
				t.Fatalf("%s\ninput: %q", d, raw)
			}
		}
	})
}
