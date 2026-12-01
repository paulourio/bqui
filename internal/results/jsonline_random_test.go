package results

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Random rows for the RowJSONLine oracle (from the chain C review):
// nested schemas, repeated fields, short rows, and values built from
// awkward pieces (escapes, invalid UTF-8, surrogates, BOM, line
// separators, malformed JSON).

// randomAtoms are the pieces random strings are made of.
var randomAtoms = []string{
	"a", "<", ">", "&", "\"", "\\", "\n", "\r", "\t", "\b", "\f", "\x00", "\x01", "\x1f", "\x7f",
	"\u2028", "\u2029", "é", "日", "😀",
	"\xff", "\xe4\xb8", "\xc0\x80", "\xed\xa0\x80", "\xed\xbf\xbf",
	"\xef\xbf\xbd", "\U0010FFFF", "\xf4\x90\x80\x80", "\u0300", "\ufeff",
	"\u00a0", "\u200b", "\xf0\x9f", "\xf0\x9f\x98", "/", " ",
}

func randomString(r *rand.Rand) string {
	var b strings.Builder

	for range r.IntN(12) {
		b.WriteString(randomAtoms[r.IntN(len(randomAtoms))])
	}

	return b.String()
}

func randomJSON(r *rand.Rand) string {
	docs := []string{
		`{ "a" : [1, 2 , {"b":"x <y> & "}] }`, ` [ ] `, `"str"`, ` 12.5e3 `, `{bad`, `null`,
		"{\"k\":\"\xff\xfe\"}", "{\"k\":\"日\u2028\"}", ` true`, `"<>&"`, ``,
		"[\"\xe4\xb8\", 1]", "\t{\"x\" :\n \"" + randomString(r) + "\"}",
	}

	return docs[r.IntN(len(docs))]
}

func randomField(r *rand.Rand, depth int) Field {
	types := []string{
		TypeString, TypeBytes, TypeJSON, TypeInt64, TypeFloat64, TypeBool,
		TypeTimestamp, TypeNumeric, TypeBigNumeric, TypeStruct,
	}

	t := types[r.IntN(len(types))]
	if t == TypeStruct && depth > 2 {
		t = TypeString
	}

	f := Field{Name: randomString(r), Type: t, Repeated: r.IntN(3) == 0}
	if t == TypeStruct {
		for range r.IntN(4) {
			f.Fields = append(f.Fields, randomField(r, depth+1))
		}
	}

	return f
}

func randomScalar(r *rand.Rand, f Field) any {
	if r.IntN(6) == 0 {
		return nil
	}

	switch f.Type {
	case TypeString:
		return randomString(r)
	case TypeBytes:
		b := make([]byte, r.IntN(10))
		for i := range b {
			b[i] = byte(r.IntN(256))
		}

		return b
	case TypeJSON:
		return randomJSON(r)
	case TypeInt64:
		return int64(r.Uint64())
	case TypeFloat64:
		return []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, math.Copysign(0, -1), 1e300, 5e-324, r.Float64()}[r.IntN(8)]
	case TypeBool:
		return r.IntN(2) == 0
	case TypeTimestamp:
		return time.Unix(r.Int64N(1<<34), r.Int64N(1e9)).UTC()
	case TypeNumeric, TypeBigNumeric:
		return []string{"-1.5", "99999999999999999999999999999.999999999", "0"}[r.IntN(3)]
	case TypeStruct:
		return randomRow(r, f.Fields)
	}

	return nil
}

func randomValue(r *rand.Rand, f Field) any {
	if !f.Repeated {
		return randomScalar(r, f)
	}

	if r.IntN(5) == 0 {
		return nil
	}

	items := []any{}
	for range r.IntN(4) {
		items = append(items, randomScalar(r, f))
	}

	return items
}

func randomRow(r *rand.Rand, fields []Field) []any {
	n := len(fields)
	if n > 0 && r.IntN(5) == 0 {
		n = r.IntN(n) // a short row
	}

	row := []any{}
	for i := range n {
		row = append(row, randomValue(r, fields[i]))
	}

	return row
}

// checkRandomRow runs the oracle at every cap on the row seeds give.
func checkRandomRow(t *testing.T, seed, seed2 uint64) {
	t.Helper()

	r := rand.New(rand.NewPCG(seed, seed2))

	var fields []Field
	for range r.IntN(5) {
		fields = append(fields, randomField(r, 0))
	}

	row := randomRow(r, fields)
	n := utf8.RuneCount(AppendRowJSON(nil, fields, row))

	for c := 0; c <= n+1; c++ {
		checkLine(t, fields, row, c)
	}
}

func FuzzRowJSONLineRandomRows(f *testing.F) {
	for i := range uint64(20) {
		f.Add(i, i*7)
	}

	f.Fuzz(checkRandomRow)
}

func TestRowJSONLineRandomRows(t *testing.T) {
	for seed := range uint64(5000) {
		checkRandomRow(t, seed, 99)
	}
}

// Caps at the ends of int neither panic nor change the line.
func TestRowJSONLineHugeCap(t *testing.T) {
	fields := []Field{{Name: "s", Type: TypeString}, {Name: "b", Type: TypeBytes}}
	row := []any{"x<y", []byte("abcdef")}

	for _, c := range []int{math.MaxInt, math.MaxInt - 2, -5} {
		checkLine(t, fields, row, max(c, 0))

		if head, more := RowJSONLine(fields, row, c); c < 0 && (len(head) != 0 || more == 0) {
			t.Errorf("cap %d: head %q, more %d; want nothing kept", c, head, more)
		}
	}
}
