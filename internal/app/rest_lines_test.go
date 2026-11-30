package app

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// decodedRESTGrid decodes rows into a MemoryStore grid: the reference for
// line layout.
func decodedRESTGrid(t *testing.T, schema []*bigquery.TableFieldSchema, raws ...[]byte) *results.Grid {
	t.Helper()

	m := &results.MemoryStore{}
	g := results.NewGrid(results.FieldsFromREST(schema), m)

	for _, raw := range raws {
		rows, err := bq.DecodeRowsJSON(schema, raw)
		if err != nil {
			t.Fatal(err)
		}

		results.AppendRows(g, m, rows)
	}

	g.Finish(nil)

	return g
}

// sameLayout checks rows, lines and every row's first line.
func sameLayout(t *testing.T, got, want *results.Grid) {
	t.Helper()

	rows, lines, _ := want.Size()
	if r, l, _ := got.Size(); r != rows || l != lines {
		t.Fatalf("size %d rows %d lines, want %d, %d", r, l, rows, lines)
	}

	for row := range rows {
		a, aerr := got.FirstLine(row)
		b, berr := want.FirstLine(row)

		if aerr != nil || berr != nil || a != b {
			t.Fatalf("row %d starts at line %d (%v), want %d (%v)", row, a, aerr, b, berr)
		}
	}
}

// TestRESTSpillCountsLinesWithoutDecoding ingests 25k fake rows through
// restSink: the layout equals a decoded grid's, and ingest allocates like
// a line count, not like a row decode (about 25 allocations per row).
func TestRESTSpillCountsLinesWithoutDecoding(t *testing.T) {
	const rows, page = 25_000, 10_000

	schema := FakeOrdersSchema().Fields
	sink := newRESTSink(t.TempDir(), results.FieldsFromREST(schema), schema, slog.New(slog.DiscardHandler))

	t.Cleanup(func() { _ = sink.spill.Close() })

	if sink.spill == nil {
		t.Fatal("restSink did not spill")
	}

	var raws [][]byte

	for start := 0; start < rows; start += page {
		raw := restWireRows(t, start, min(page, rows-start))
		raws = append(raws, raw)

		if _, err := sink.appendPage(raw); err != nil {
			t.Fatal(err)
		}
	}

	sink.g.Finish(nil)
	sameLayout(t, sink.g, decodedRESTGrid(t, schema, raws...))

	if n := sink.g.ChunkLoads(); n != 0 {
		t.Fatalf("%d chunk loads before any read", n)
	}

	probe := newRESTSink(t.TempDir(), results.FieldsFromREST(schema), schema, slog.New(slog.DiscardHandler))

	t.Cleanup(func() { _ = probe.spill.Close() })

	allocs := testing.AllocsPerRun(3, func() {
		if _, err := probe.appendPage(raws[0]); err != nil {
			t.Fatal(err)
		}
	})

	if perRow := allocs / page; perRow > 1 {
		t.Errorf("ingest of %d rows: %.0f allocations (%.2f per row), as if it decoded them", page, allocs, perRow)
	}
}

// TestRESTSpillLineCap ingests rows of 10,001, 10,000 and 9,999 REPEATED
// elements: each takes at most MaxLinesPerRow lines.
func TestRESTSpillLineCap(t *testing.T) {
	schema := []*bigquery.TableFieldSchema{{Name: "tags", Type: "STRING", Mode: "REPEATED"}}
	sink := newRESTSink(t.TempDir(), results.FieldsFromREST(schema), schema, slog.New(slog.DiscardHandler))

	t.Cleanup(func() { _ = sink.spill.Close() })

	ns := []int{results.MaxLinesPerRow + 1, results.MaxLinesPerRow, results.MaxLinesPerRow - 1}

	var trs []*bigquery.TableRow

	for _, n := range ns {
		items := make([]any, n)
		for i := range items {
			items[i] = map[string]any{"v": "t"}
		}

		trs = append(trs, &bigquery.TableRow{F: []*bigquery.TableCell{{V: items}}})
	}

	raw, err := bq.EncodeRows(trs)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = sink.appendPage(raw); err != nil {
		t.Fatal(err)
	}

	sink.g.Finish(nil)

	_, lines, _ := sink.g.Size()
	starts := []int64{0, 0, 0, lines}

	for i := 1; i < 3; i++ {
		if starts[i], err = sink.g.FirstLine(int64(i)); err != nil {
			t.Fatal(err)
		}
	}

	for i, n := range ns {
		if got, want := starts[i+1]-starts[i], int64(min(n, results.MaxLinesPerRow)); got != want {
			t.Errorf("row of %d elements: %d lines, want %d", n, got, want)
		}
	}
}

// restRowGen writes random REST rows for random nested schemas.
type restRowGen struct{ rng *rand.Rand }

func (g *restRowGen) schema(depth int) []*bigquery.TableFieldSchema {
	fields := make([]*bigquery.TableFieldSchema, 1+g.rng.IntN(4))

	for i := range fields {
		f := &bigquery.TableFieldSchema{Name: fmt.Sprintf("f%d_%d", depth, i), Type: []string{"INTEGER", "STRING", "NUMERIC", "BOOLEAN"}[g.rng.IntN(4)]}
		if g.rng.IntN(3) == 0 {
			f.Mode = "REPEATED"
		}

		if depth > 0 && g.rng.IntN(2) == 0 {
			f.Type = "RECORD"
			f.Fields = g.schema(depth - 1)
		}

		fields[i] = f
	}

	return fields
}

func (g *restRowGen) cells(fields []*bigquery.TableFieldSchema) []any {
	cells := make([]any, len(fields))
	for i, f := range fields {
		cells[i] = map[string]any{"v": g.field(f)}
	}

	return cells
}

func (g *restRowGen) field(f *bigquery.TableFieldSchema) any {
	if f.Mode != "REPEATED" {
		return g.value(f)
	}

	switch g.rng.IntN(6) {
	case 0:
		return nil // NULL array
	case 1:
		return []any{}
	}

	items := make([]any, 1+g.rng.IntN(5))
	for i := range items {
		if v := g.value(f); g.rng.IntN(4) == 0 && f.Type != "RECORD" {
			items[i] = v // a bare item
		} else {
			items[i] = map[string]any{"v": v}
		}
	}

	return items
}

func (g *restRowGen) value(f *bigquery.TableFieldSchema) any {
	if g.rng.IntN(6) == 0 {
		return nil
	}

	switch f.Type {
	case "RECORD":
		return map[string]any{"f": g.cells(f.Fields)}
	case "BOOLEAN":
		return "true"
	}

	return "1"
}

// TestRowLineCountsMatchResultsLines pins bq's copy of the line rule to
// results.Lines: on random nested schemas and rows (NULL records, empty
// and NULL arrays, bare and {"v":…} items, repeated records in records),
// LineCounts equals results.LineCounts over Decode's rows.
func TestRowLineCountsMatchResultsLines(t *testing.T) {
	g := &restRowGen{rng: rand.New(rand.NewPCG(21, 34))}

	for s := range 200 {
		schema := g.schema(3)

		rows := make([]map[string]any, 1+g.rng.IntN(20))
		for i := range rows {
			rows[i] = map[string]any{"f": g.cells(schema)}
		}

		raw, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}

		dec := bq.NewRowDecoder(schema)

		decoded, err := dec.Decode(raw)
		if err != nil {
			t.Fatalf("schema %d: %v", s, err)
		}

		counts, err := dec.LineCounts(raw, results.MaxLinesPerRow)
		if err != nil {
			t.Fatalf("schema %d: LineCounts: %v", s, err)
		}

		if want := results.LineCounts(results.FieldsFromREST(schema), decoded); !slices.Equal(counts, want) {
			t.Fatalf("schema %d: LineCounts %v, results.LineCounts %v\nrows: %s", s, counts, want, raw)
		}
	}
}
