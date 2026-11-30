package bq

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
)

// testMaxLines is results.MaxLinesPerRow, the cap the app passes.
const testMaxLines = 10_000

// refLines is the console line rule over a decoded row, written from its
// definition (results.Lines) and independent of LineCounts.
func refLines(fields []*bigquery.TableFieldSchema, row []any) int {
	n := 1

	for i, f := range fields {
		var v any
		if i < len(row) {
			v = row[i]
		}

		if f.Mode != "REPEATED" {
			n = max(n, refElemLines(f, v))

			continue
		}

		items, _ := v.([]any)
		sum := 0

		for _, it := range items {
			sum += refElemLines(f, it)
		}

		n = max(n, sum)
	}

	return n
}

func refElemLines(f *bigquery.TableFieldSchema, v any) int {
	vals, ok := v.([]any)
	if !isRecord(f.Type) || len(f.Fields) == 0 || !ok {
		return 1
	}

	return refLines(f.Fields, vals)
}

// lineDiff compares LineCounts with Decode: the same error, or one count
// per row equal to refLines capped at maxLines.
func lineDiff(fields []*bigquery.TableFieldSchema, raw []byte, maxLines int) string {
	d := NewRowDecoder(fields)
	rows, derr := d.Decode(raw)
	counts, lerr := d.LineCounts(raw, maxLines)

	switch {
	case derr != nil || lerr != nil:
		if derr == nil || lerr == nil || derr.Error() != lerr.Error() || errors.Is(derr, ErrBadRow) != errors.Is(lerr, ErrBadRow) {
			return fmt.Sprintf("LineCounts error %v, Decode error %v", lerr, derr)
		}
	case len(counts) != len(rows):
		return fmt.Sprintf("LineCounts counted %d rows, Decode %d", len(counts), len(rows))
	default:
		for i, row := range rows {
			if want := min(refLines(fields, row), maxLines); counts[i] != want {
				return fmt.Sprintf("row %d: %d lines, want %d", i, counts[i], want)
			}
		}
	}

	return ""
}

func checkLines(t *testing.T, fields []*bigquery.TableFieldSchema, raw []byte) {
	t.Helper()

	if d := lineDiff(fields, raw, testMaxLines); d != "" {
		t.Errorf("%s\ninput: %.400s", d, raw)
	}
}

func TestRowLineCountsCorpus(t *testing.T) {
	base, cases := decodeCorpus()

	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			checkLines(t, nestedSchema(), []byte("["+r+"]"))
			checkLines(t, nestedSchema(), []byte("["+base+","+r+"]"))
		})
	}

	for _, raw := range []string{"", "  ", "null", "[]", " [ ] ", "[" + rowJSON + "," + rowJSON + "]", `{"f":[]}`, "[1]"} {
		checkLines(t, nestedSchema(), []byte(raw))
	}
}

func TestRowLineCountsGenerated(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 17))
	w := &rowWriter{rng: rng}

	schemas := [][]*bigquery.TableFieldSchema{nestedSchema(), scalarSchema(), deepSchema(15)}
	for range 60 {
		schemas = append(schemas, genSchema(rng, rng.IntN(7), 6))
	}

	counted := 0

	for si, fields := range schemas {
		for range 40 {
			raw := w.rows(fields, 1+rng.IntN(4))
			if d := lineDiff(fields, raw, testMaxLines); d != "" {
				t.Fatalf("schema %d: %s\ninput: %.600s", si, d, raw)
			}

			if _, err := NewRowDecoder(fields).LineCounts(raw, testMaxLines); err == nil {
				counted++
			}
		}
	}

	if total := len(schemas) * 40; counted < total/4 {
		t.Errorf("only %d of %d generated inputs count", counted, total)
	}
}

// TestRowLineCountsCap crosses the line cap with REPEATED elements, bare
// and inside a RECORD, with controls at and under it.
func TestRowLineCountsCap(t *testing.T) {
	fields := []*bigquery.TableFieldSchema{
		{Name: "tags", Type: "STRING", Mode: "REPEATED"},
		{Name: "r", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{{Name: "xs", Type: "INTEGER", Mode: "REPEATED"}}},
	}

	arr := func(n int, item string) string {
		return "[" + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + "]"
	}

	for _, n := range []int{testMaxLines + 1, testMaxLines, testMaxLines - 1} {
		for _, row := range []string{
			`{"f":[{"v":` + arr(n, `{"v":"t"}`) + `},{"v":null}]}`,
			`{"f":[{"v":[]},{"v":{"f":[{"v":` + arr(n, `{"v":"1"}`) + `}]}}]}`,
		} {
			raw := []byte("[" + row + "]")

			counts, err := NewRowDecoder(fields).LineCounts(raw, testMaxLines)
			if want := min(n, testMaxLines); err != nil || len(counts) != 1 || counts[0] != want {
				t.Fatalf("%d elements: %v, %v; want [%d]", n, counts, err, want)
			}

			checkLines(t, fields, raw)
		}
	}
}

// fixtureChunk is n rows of rowJSON, as a REST spill chunk holds them.
func fixtureChunk(n int) []byte {
	return []byte("[" + strings.TrimSuffix(strings.Repeat(rowJSON+",", n), ",") + "]")
}

func TestRowLineCountsAllocs(t *testing.T) {
	raw := fixtureChunk(1024)
	d := NewRowDecoder(nestedSchema())

	// The count slice grows by appending; values are never built.
	if a := testing.AllocsPerRun(5, func() { _, _ = d.LineCounts(raw, testMaxLines) }); a > 20 {
		t.Errorf("LineCounts of 1,024 rows: %.0f allocations", a)
	}
}

func FuzzRowLineCounts(f *testing.F) {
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
			_, _ = NewRowDecoder(fields).LineCounts(raw, testMaxLines) // must not panic

			if !json.Valid(raw) {
				continue
			}

			if d := lineDiff(fields, raw, testMaxLines); d != "" {
				t.Fatalf("%s\ninput: %q", d, raw)
			}
		}
	})
}

// BenchmarkRowLineCounts counts the lines of a 1,024-row chunk, against
// decoding it.
func BenchmarkRowLineCounts(b *testing.B) {
	raw := fixtureChunk(1024)
	d := NewRowDecoder(nestedSchema())

	b.Run("lines", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			if _, err := d.LineCounts(raw, testMaxLines); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("decode", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			if _, err := d.Decode(raw); err != nil {
				b.Fatal(err)
			}
		}
	})
}
