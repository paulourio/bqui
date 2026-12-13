package results

import (
	"bytes"
	"encoding/json"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// cutRunes is the oracle: the first n runes of s and how many follow.
func cutRunes(s string, n int) (string, int64) {
	k := 0
	for i := range s {
		if k == n {
			return s[:i], int64(utf8.RuneCountInString(s[i:]))
		}

		k++
	}

	return s, 0
}

func checkLine(t testing.TB, fields []Field, row []any, maxRunes int) {
	t.Helper()

	full := string(AppendRowJSON(nil, fields, row))
	wantHead, wantMore := cutRunes(full, maxRunes)

	head, more := RowJSONLine(fields, row, maxRunes)
	if string(head) != wantHead || more != wantMore {
		t.Fatalf("cap %d: got head %q (%d runes) more %d\nwant head %q (%d runes) more %d",
			maxRunes, clip(string(head)), utf8.RuneCount(head), more,
			clip(wantHead), utf8.RuneCountInString(wantHead), wantMore)
	}
}

func clip(s string) string {
	if len(s) > 200 {
		return s[:100] + "…" + s[len(s)-100:]
	}

	return s
}

func lineRunes(fields []Field, row []any) int {
	return utf8.RuneCount(AppendRowJSON(nil, fields, row))
}

// checkEveryCap runs the oracle for every cap from 0 to one past the line.
func checkEveryCap(t *testing.T, fields []Field, row []any) {
	t.Helper()

	for c := range lineRunes(fields, row) + 2 {
		checkLine(t, fields, row, c)
	}
}

// checkCapsAround runs the oracle at 0, 1, k−1, k, k+1 for each rune
// index k, and at the line's end.
func checkCapsAround(t *testing.T, fields []Field, row []any, ks ...int) {
	t.Helper()

	n := lineRunes(fields, row)
	caps := []int{0, 1, n - 1, n, n + 1}

	for _, k := range ks {
		caps = append(caps, k-1, k, k+1)
	}

	for _, c := range caps {
		checkLine(t, fields, row, max(c, 0))
	}
}

func TestRowJSONLineMatchesAppendRowJSON(t *testing.T) {
	str := func(name string) Field { return Field{Name: name, Type: TypeString} }
	ts := time.Date(2024, 3, 1, 12, 30, 45, 123456000, time.UTC)
	inner := []Field{{Name: "n", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}
	nested := []Field{
		{Name: "rec", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "id", Type: TypeInt64},
			{Name: "sub", Type: TypeStruct, Repeated: true, Fields: inner},
		}},
		{Name: "empty", Type: TypeStruct, Repeated: true, Fields: inner},
	}

	cases := []struct {
		name   string
		fields []Field
		row    []any
	}{
		{"escapes", []Field{str("k\"\\")}, []any{"a\"b\\c\nd\be\ff\x01g\x1fh<i>j&k\u2028l\u2029m\tn\ro"}},
		{"invalid utf8", []Field{str("s")}, []any{"ab\xffc\xe4\xb8d\xc0\x80e\xed\xa0\x80"}},
		{"multibyte", []Field{str("名前")}, []any{"日本語😀é"}},
		{"bytes", []Field{{Name: "b", Type: TypeBytes}}, []any{[]byte("hello, world!")}},
		{"bytes empty", []Field{{Name: "b", Type: TypeBytes}}, []any{[]byte{}}},
		{"json whitespace", []Field{{Name: "j", Type: TypeJSON}}, []any{"{ \"a\" : [1, 2 ,{\"b\":\"x <y>\"}] }"}},
		{"json invalid", []Field{{Name: "j", Type: TypeJSON}}, []any{"{not json <"}},
		{"floats", []Field{
			{Name: "nan", Type: TypeFloat64},
			{Name: "inf", Type: TypeFloat64},
			{Name: "ninf", Type: TypeFloat64},
			{Name: "x", Type: TypeFloat64},
		}, []any{math.NaN(), math.Inf(1), math.Inf(-1), 1.5e-7}},
		{"scalars", []Field{
			{Name: "ts", Type: TypeTimestamp},
			{Name: "i", Type: TypeInt64},
			{Name: "b", Type: TypeBool},
			{Name: "null", Type: TypeString},
		}, []any{ts, int64(-42), true, nil}},
		{"short row", []Field{str("a"), str("b")}, []any{"x"}},
		{"nested", nested, []any{
			[]any{
				[]any{int64(1), []any{[]any{int64(2), []any{"x", "y"}}, []any{nil, []any{}}}},
				[]any{int64(3), []any{}},
			},
			[]any{},
		}},
		{"empty fields", nil, nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { checkEveryCap(t, c.fields, c.row) })
	}
}

// The prefix the encoder sees ends at 64 KiB-ish input offsets in these
// rows; caps land on, before and after the awkward rune.
func TestRowJSONLineLongStrings(t *testing.T) {
	const piece = 64 << 10

	fields := []Field{{Name: "s", Type: TypeString}}
	head := len(`{"s":"`)

	cases := map[string]string{
		"invalid at boundary":   strings.Repeat("a", piece-1) + "\xff\xe4\xb8" + strings.Repeat("b", 10),
		"multibyte at boundary": strings.Repeat("a", piece-1) + "日本語" + strings.Repeat("<", 10),
		"escapes at boundary":   strings.Repeat("a", piece-2) + "\"\u2028\x01" + strings.Repeat("c", 10),
	}

	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			checkCapsAround(t, fields, []any{s}, head+piece-2, head+piece-1, head+piece, head+piece+3)
		})
	}

	t.Run("bytes cut inside a group", func(t *testing.T) {
		b := make([]byte, 3*piece+2)
		for i := range b {
			b[i] = byte(i * 7)
		}

		bf := []Field{{Name: "b", Type: TypeBytes}}
		k := len(`{"b":"`) + 4*piece

		checkCapsAround(t, bf, []any{b}, k-2, k, k+2, k+3, k+5)
	})
}

func FuzzRowJSONLine(f *testing.F) {
	f.Add("plain", false, false, 3)
	f.Add("a\"b\\c\n<>&\u2028\u2029\x01", false, false, 9)
	f.Add("ab\xffc\xe4\xb8d", false, false, 5)
	f.Add("日本語😀", true, false, 4)
	f.Add("{ \"a\" : [1, 2] }", false, true, 7)
	f.Add("{bad", false, true, 2)
	f.Add("", true, false, 0)

	f.Fuzz(func(t *testing.T, s string, asBytes, asJSON bool, maxRunes int) {
		fields := []Field{{Name: "k\u2028", Type: TypeString}, {Name: "n", Type: TypeInt64}}

		var v any = s
		if asBytes {
			fields[0].Type, v = TypeBytes, []byte(s)
		} else if asJSON {
			fields[0].Type = TypeJSON
		}

		row := []any{v, int64(7)}
		n := lineRunes(fields, row)
		checkLine(t, fields, row, int(uint(maxRunes)%uint(n+2)))
	})
}

func allocated(fn func()) uint64 {
	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)

	return after.TotalAlloc - before.TotalAlloc
}

// A 64 MiB value cut at 4,096 runes allocates under 1 MiB; the control
// (the whole line) allocates the value's size, so the measure is sound.
func TestRowJSONLineBoundsMemory(t *testing.T) {
	const (
		size  = 64 << 20
		limit = 1 << 20
		cutAt = 4096
	)

	big := strings.Repeat("ab<日\n", size/8)
	raw := []byte(big)
	// A JSON value with whitespace to drop, and strings that keep theirs.
	doc := "[" + strings.Repeat(`1, "a b",`+"\n", size/12) + "1]"

	cases := []struct {
		name  string
		field Field
		v     any
	}{
		{"string", Field{Name: "s", Type: TypeString}, big},
		{"bytes", Field{Name: "b", Type: TypeBytes}, raw},
		{"json", Field{Name: "j", Type: TypeJSON}, doc},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fields, row := []Field{c.field}, []any{c.v}

			var full []byte

			control := allocated(func() { full = AppendRowJSON(nil, fields, row) })
			if control < size {
				t.Fatalf("control: AppendRowJSON allocated %d bytes, want ≥ %d", control, size)
			}

			wantHead, wantMore := cutRunes(string(full), cutAt)
			full = nil

			var (
				head []byte
				more int64
			)

			got := allocated(func() { head, more = RowJSONLine(fields, row, cutAt) })
			if got >= limit {
				t.Fatalf("RowJSONLine allocated %d bytes, want < %d", got, limit)
			}

			if string(head) != wantHead || more != wantMore {
				t.Fatalf("got %d head runes, more %d; want %d, %d",
					utf8.RuneCount(head), more, utf8.RuneCountInString(wantHead), wantMore)
			}
		})
	}
}

// TestAppendRowJSONLimitBoundsMemory verifies AppendRowJSONLimit never grows
// by len(s) when maxBytes is small, and matches encoding/json across the
// smallStringThreshold boundary (<= 64 vs > 64 bytes).
func TestAppendRowJSONLimitBoundsMemory(t *testing.T) {
	const (
		size     = 64 << 20
		limit    = 1 << 20
		maxBytes = 4096
	)

	fields := []Field{{Name: "s", Type: TypeString}}

	for _, tc := range []struct {
		name string
		val  string
	}{
		{"plain", strings.Repeat("a", size)},
		{"escaped", strings.Repeat("ab<日\n", size/8)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := []any{tc.val}

			var (
				out []byte
				ok  bool
			)

			got := allocated(func() { out, ok = AppendRowJSONLimit(nil, fields, row, maxBytes) })
			if ok || len(out) > maxBytes {
				t.Fatalf("AppendRowJSONLimit(maxBytes=%d): ok=%v len=%d", maxBytes, ok, len(out))
			}

			if got >= limit {
				t.Fatalf("AppendRowJSONLimit allocated %d bytes, want < %d", got, limit)
			}
		})
	}

	t.Run("threshold and escapes", func(t *testing.T) {
		unit := "a\"b\\c\nd\x01e<f>g&h\u2028i\u2029j日\xff"
		samples := []string{
			strings.Repeat("x", smallStringThreshold-1),
			strings.Repeat("x", smallStringThreshold),
			strings.Repeat("x", smallStringThreshold+1),
			strings.Repeat(unit, 3),
			strings.Repeat(unit, 200),
		}

		for _, s := range samples {
			wantStr, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}

			want := `{"s":` + string(wantStr) + `}`
			row := []any{s}
			full := AppendRowJSON(nil, fields, row)

			if string(full) != want {
				t.Fatalf("len=%d: got %s, want %s", len(s), clip(string(full)), clip(want))
			}

			if n := RowJSONBytes(fields, row); n != len(full) {
				t.Fatalf("len=%d: RowJSONBytes=%d, want %d", len(s), n, len(full))
			}

			if out, ok := AppendRowJSONLimit(nil, fields, row, len(full)); !ok || !bytes.Equal(out, full) {
				t.Fatalf("len=%d exact limit: ok=%v len=%d want=%d", len(s), ok, len(out), len(full))
			}

			if out, ok := AppendRowJSONLimit(nil, fields, row, len(full)-1); ok || len(out) > len(full)-1 {
				t.Fatalf("len=%d under limit: ok=%v len=%d", len(s), ok, len(out))
			}
		}
	})

	t.Run("maxInt, multi-byte escape cap, TypeJSON cap, and CopyNDJSON rem==0", func(t *testing.T) {
		out, ok := AppendRowJSONLimit(nil, fields, []any{"hello"}, math.MaxInt)
		if !ok || string(out) != `{"s":"hello"}` {
			t.Fatalf("MaxInt: ok=%v out=%q", ok, out)
		}

		// len(s) == 1000 <= maxBytes-2 enters appendStringBounded, where '<' expands 6x.
		escOut, escOK := AppendRowJSONLimit(nil, fields, []any{strings.Repeat("<", 1000)}, maxBytes)
		if escOK || len(escOut) > maxBytes {
			t.Fatalf("escaped bounded overshoot: ok=%v len=%d max=%d", escOK, len(escOut), maxBytes)
		}

		// Huge TypeJSON value aborts at maxBytes without scanning/allocating 64 MiB.
		jsonFields := []Field{{Name: "j", Type: TypeJSON}}
		hugeJSON := `{"a":"` + strings.Repeat("x", size) + `"}`
		var jOut []byte
		var jOK bool
		got := allocated(func() { jOut, jOK = AppendRowJSONLimit(nil, jsonFields, []any{hugeJSON}, maxBytes) })
		if jOK || len(jOut) > maxBytes || got >= limit {
			t.Fatalf("huge TypeJSON: ok=%v len=%d alloc=%d", jOK, len(jOut), got)
		}

		// CopyLines(CopyNDJSON) with rem == 0 on row 1 must not treat 0 as unlimited.
		m := &MemoryStore{}
		g := NewGrid(fields, m)
		AppendRows(g, m, [][]any{{"x"}, {strings.Repeat("y", 16<<20)}})
		g.Finish(nil)

		var cp CopyOut
		cpAlloc := allocated(func() {
			cp = mustCopy(t, g, CopyNDJSON, lineSeq(0, 1), CopyLimits{Bytes: 11, Lines: 10})
		})
		if cp.Lines != 1 || cp.Cut != CutBytes || cpAlloc >= limit {
			t.Fatalf("CopyNDJSON rem==0: lines=%d cut=%v alloc=%d", cp.Lines, cp.Cut, cpAlloc)
		}
	})
}

func benchRow() ([]Field, []any) {
	return []Field{{Name: "id", Type: TypeInt64}, {Name: "payload", Type: TypeString}},
		[]any{int64(1), strings.Repeat("abc<日\"", 1<<20/9)}
}

func BenchmarkRowJSONLine(b *testing.B) {
	fields, row := benchRow()

	b.ReportAllocs()

	for b.Loop() {
		RowJSONLine(fields, row, 4096)
	}
}

func BenchmarkAppendRowJSONWholeRow(b *testing.B) {
	fields, row := benchRow()

	b.ReportAllocs()

	for b.Loop() {
		AppendRowJSON(nil, fields, row)
	}
}

func TestRowJSONLineAndSpansSingleAlloc(t *testing.T) {
	fields, row := benchRow()
	if a := testing.AllocsPerRun(50, func() { _, _ = RowJSONLine(fields, row, 4096) }); a != 1 {
		t.Fatalf("RowJSONLine allocs = %.1f, want 1", a)
	}

	head, _ := RowJSONLine(fields, row, 1024)
	line := string(head)
	if a := testing.AllocsPerRun(50, func() { _ = JSONSpans(line) }); a != 1 {
		t.Fatalf("JSONSpans allocs = %.1f, want 1", a)
	}
}

// BenchmarkRowJSONLineShapes measures the JSON pane's line for each row
// shape of benchShapes.
func BenchmarkRowJSONLineShapes(b *testing.B) {
	for _, s := range benchShapes() {
		b.Run(s.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _ = RowJSONLine(s.fields, s.row, 4096)
			}
		})
	}
}

// BenchmarkJSONSpans measures the highlight spans of each shape's line.
func BenchmarkJSONSpans(b *testing.B) {
	for _, s := range benchShapes() {
		head, _ := RowJSONLine(s.fields, s.row, 4096)
		line := string(head)
		b.Run(s.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = JSONSpans(line)
			}
		})
	}
}
