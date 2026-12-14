package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"

	"github.com/paulourio/bqui/internal/results"
)

func fields() []results.Field {
	return []results.Field{
		{Name: "id", Type: results.TypeInt64},
		{Name: "note", Type: results.TypeString},
		{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
			{Name: "sku", Type: results.TypeString},
			{Name: "qty", Type: results.TypeInt64},
		}},
	}
}

func rows() [][]any {
	return [][]any{
		{int64(1), "has, comma \"quoted\"", []any{[]any{"A-1", int64(2)}, []any{"B-7", int64(1)}}},
		{int64(2), nil, []any{}},
	}
}

func write(t *testing.T, f Format, opts Options) string {
	t.Helper()

	var buf bytes.Buffer

	w, err := NewRowWriter(&buf, f, fields(), opts)
	if err != nil {
		t.Fatal(err)
	}

	if err := w.WriteRows(rows()); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.String()
}

func TestCSVLinesMatchesGrid(t *testing.T) {
	out := write(t, CSV, Options{})

	recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	want := [][]string{
		{"id", "note", "items.sku", "items.qty"},
		{"1", `has, comma "quoted"`, "A-1", "2"},
		{"", "", "B-7", "1"},
		{"2", "", "", ""},
	}

	if len(recs) != len(want) {
		t.Fatalf("records = %q", recs)
	}

	for i := range want {
		if strings.Join(recs[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("line %d = %q, want %q", i, recs[i], want[i])
		}
	}
}

func TestCSVJSONCells(t *testing.T) {
	recs, err := csv.NewReader(strings.NewReader(write(t, CSV, Options{CSVNesting: CSVJSONCells}))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	if len(recs) != 3 || recs[0][2] != "items" || recs[1][2] != `[{"sku":"A-1","qty":"2"},{"sku":"B-7","qty":"1"}]` || recs[2][2] != "[]" {
		t.Fatalf("records = %q", recs)
	}
}

func TestNDJSON(t *testing.T) {
	out := write(t, NDJSON, Options{})
	lines := strings.Split(strings.TrimSpace(out), "\n")

	if len(lines) != 2 || !strings.HasPrefix(lines[1], `{"id":"2","note":null,"items":[]}`) {
		t.Fatalf("ndjson = %q", out)
	}

	if _, err := NewRowWriter(&bytes.Buffer{}, Parquet, fields(), Options{}); err == nil {
		t.Error("Parquet must refuse rows")
	}
}

func record(t *testing.T, mem memory.Allocator) arrow.RecordBatch {
	t.Helper()

	item := arrow.StructOf(arrow.Field{Name: "sku", Type: arrow.BinaryTypes.String, Nullable: true})
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "id", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "items", Type: arrow.ListOf(item)},
	}, nil)

	b := array.NewRecordBuilder(mem, schema)
	defer b.Release()

	b.Field(0).(*array.Int64Builder).AppendValues([]int64{1, 2}, nil)
	lb := b.Field(1).(*array.ListBuilder)
	sb := lb.ValueBuilder().(*array.StructBuilder)

	lb.Append(true)
	sb.Append(true)
	sb.FieldBuilder(0).(*array.StringBuilder).Append("A-1")
	lb.Append(true)

	return b.NewRecordBatch()
}

func TestParquetRoundTrip(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	rec := record(t, mem)
	defer rec.Release()

	for _, f := range []Format{Parquet} {
		var buf bytes.Buffer

		w, err := NewRecordWriter(&buf, f, rec.Schema())
		if err != nil {
			t.Fatal(err)
		}

		if err := w.Write(rec); err != nil {
			t.Fatal(err)
		}

		if err := w.Close(); err != nil {
			t.Fatal(err)
		}

		var n int64
		var sku string

		switch f {
		case Parquet:
			pf, err := file.NewParquetReader(bytes.NewReader(buf.Bytes()))
			if err != nil {
				t.Fatal(err)
			}

			fr, err := pqarrow.NewFileReader(pf, pqarrow.ArrowReadProperties{}, memory.NewGoAllocator())
			if err != nil {
				t.Fatal(err)
			}

			tbl, err := fr.ReadTable(context.Background())
			if err != nil {
				t.Fatal(err)
			}

			n = tbl.NumRows()
			sku = tbl.Column(1).Data().Chunk(0).(*array.List).ListValues().(*array.Struct).Field(0).(*array.String).Value(0)
			tbl.Release()
		case CSV, NDJSON, XLSX:
		}

		if n != 2 || sku != "A-1" {
			t.Errorf("%s round trip: %d rows, sku %q", f, n, sku)
		}
	}
}

func TestRowWriterZeroFieldsDoesNotPanic(t *testing.T) {
	for _, tc := range []struct {
		name string
		fmt  Format
		opts Options
		want string
	}{
		{name: "csv_lines", fmt: CSV, opts: Options{CSVNesting: CSVLines}, want: "\n"},
		{name: "csv_json_cells", fmt: CSV, opts: Options{CSVNesting: CSVJSONCells}, want: "\n\n"},
		{name: "ndjson", fmt: NDJSON, opts: Options{}, want: "{}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer

			w, err := NewRowWriter(&buf, tc.fmt, nil, tc.opts)
			if err != nil {
				t.Fatal(err)
			}

			if err := w.WriteRows([][]any{{}}); err != nil {
				t.Fatal(err)
			}

			if err := w.Close(); err != nil {
				t.Fatal(err)
			}

			if buf.String() != tc.want {
				t.Errorf("got %q, want %q", buf.String(), tc.want)
			}
		})
	}
}

func TestRecordTypeParityCSVJSONCellsAndNDJSON(t *testing.T) {
	recFields := []results.Field{
		{Name: "id", Type: results.TypeInt64},
		{Name: "meta", Type: "RECORD", Fields: []results.Field{
			{Name: "a", Type: results.TypeString},
		}},
	}
	rows := [][]any{{int64(1), []any{"hello"}}}

	var csvBuf bytes.Buffer
	cw, err := NewRowWriter(&csvBuf, CSV, recFields, Options{CSVNesting: CSVJSONCells})
	if err != nil {
		t.Fatal(err)
	}

	if werr := cw.WriteRows(rows); werr != nil {
		t.Fatal(werr)
	}

	if cerr := cw.Close(); cerr != nil {
		t.Fatal(cerr)
	}

	recs, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[1][1] != `{"a":"hello"}` {
		t.Fatalf("CSVJSONCells(RECORD) = %q, want {\"a\":\"hello\"}", recs)
	}

	var jsonBuf bytes.Buffer
	jw, err := NewRowWriter(&jsonBuf, NDJSON, recFields, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if werr := jw.WriteRows(rows); werr != nil {
		t.Fatal(werr)
	}

	if cerr := jw.Close(); cerr != nil {
		t.Fatal(cerr)
	}

	if got := strings.TrimSpace(jsonBuf.String()); got != `{"id":"1","meta":{"a":"hello"}}` {
		t.Fatalf("NDJSON(RECORD) = %q", got)
	}
}

type countWriter struct {
	buf    bytes.Buffer
	writes int
}

func (w *countWriter) Write(p []byte) (int, error) {
	w.writes++

	return w.buf.Write(p)
}

func TestNDJSONFlushAndBufferRelease(t *testing.T) {
	fields := []results.Field{{Name: "s", Type: results.TypeString}}
	cw := &countWriter{}

	w, err := NewRowWriter(cw, NDJSON, fields, Options{})
	if err != nil {
		t.Fatal(err)
	}

	nw := w.(*ndjsonWriter)

	// 20 rows of 10 KiB each (~200 KiB total) should flush multiple times at 64 KiB.
	rows := make([][]any, 20)
	chunk := strings.Repeat("a", 10<<10)

	for i := range rows {
		rows[i] = []any{chunk}
	}

	if err := w.WriteRows(rows); err != nil {
		t.Fatal(err)
	}

	if cw.writes < 3 {
		t.Errorf("writes = %d, want >= 3 flushes for ~200 KiB batch at 64 KiB threshold", cw.writes)
	}

	// A single >1 MiB row triggers buffer release after flush.
	huge := strings.Repeat("b", ndjsonMaxBufCap+1024)
	if err := w.WriteRows([][]any{{huge}}); err != nil {
		t.Fatal(err)
	}

	if cap(nw.buf) > ndjsonMaxBufCap {
		t.Errorf("cap(ndjsonWriter.buf) = %d after >1 MiB row, want released", cap(nw.buf))
	}
}

func TestTextUnitsStopsAtMaxChars(t *testing.T) {
	const limit = 100

	at := strings.Repeat("a", limit)
	if got := textUnits(at, limit); got != limit {
		t.Fatalf("at limit: got %d, want %d", got, limit)
	}

	over := strings.Repeat("a", 1<<20)
	if got := textUnits(over, limit); got != limit+1 {
		t.Fatalf("over limit: got %d, want %d (early stop)", got, limit+1)
	}
}

func TestSparseExportWideNestedRow(t *testing.T) {
	// 50 scalar columns + 1 repeated column of 500 elements: verify CSV and
	// XLSX sparse paths emit exact line count and cell values.
	fields := make([]results.Field, 0, 51)
	row := make([]any, 0, 51)

	for i := range 50 {
		fields = append(fields, results.Field{Name: "c" + string(rune('a'+i%26)) + string(rune('0'+i/26)), Type: results.TypeInt64})
		row = append(row, int64(i))
	}

	items := make([]any, 500)
	for i := range items {
		items[i] = "v"
	}

	fields = append(fields, results.Field{Name: "arr", Type: results.TypeString, Repeated: true})
	row = append(row, items)

	var csvBuf bytes.Buffer
	cw, err := NewRowWriter(&csvBuf, CSV, fields, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err = cw.WriteRows([][]any{row}); err != nil {
		t.Fatal(err)
	}

	if err = cw.Close(); err != nil {
		t.Fatal(err)
	}

	recs, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	if len(recs) != 501 || recs[1][0] != "0" || recs[1][50] != "v" || recs[2][0] != "" || recs[500][50] != "v" {
		t.Fatalf("wide sparse CSV: rows=%d row1[0]=%q row2[0]=%q row500[50]=%q", len(recs), recs[1][0], recs[2][0], recs[500][50])
	}

	var xlsxBuf bytes.Buffer
	xw, err := NewRowWriter(&xlsxBuf, XLSX, fields, Options{Table: true})
	if err != nil {
		t.Fatal(err)
	}

	if err := xw.WriteRows([][]any{row}); err != nil {
		t.Fatal(err)
	}

	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}

	if xlsxBuf.Len() == 0 {
		t.Fatal("empty XLSX output")
	}
}

// TestParquetWritesInterval: Parquet export writes a BigQuery INTERVAL
// (Arrow month-day-nano) column.
func TestParquetWritesInterval(t *testing.T) {
	mem := memory.NewGoAllocator()
	sc := arrow.NewSchema([]arrow.Field{
		{Name: "iv", Type: arrow.FixedWidthTypes.MonthDayNanoInterval, Nullable: true},
	}, nil)
	rb := array.NewRecordBuilder(mem, sc)
	defer rb.Release()
	rb.Field(0).(*array.MonthDayNanoIntervalBuilder).Append(
		arrow.MonthDayNanoInterval{Months: 14, Days: 3, Nanoseconds: 4_000_000},
	)
	rec := rb.NewRecordBatch()
	defer rec.Release()

	var buf bytes.Buffer
	w, err := NewRecordWriter(&buf, Parquet, sc)
	if err != nil {
		t.Fatalf("NewRecordWriter(Parquet, INTERVAL) failed: %v", err)
	}
	if err := w.Write(rec); err != nil {
		t.Fatalf("RecordWriter.Write(INTERVAL) failed: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("RecordWriter.Close(INTERVAL) failed: %v", err)
	}
}

func TestParquetNestedIntervalRoundTrip(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	st := arrow.StructOf(arrow.Field{Name: "iv", Type: arrow.FixedWidthTypes.MonthDayNanoInterval, Nullable: true})
	sc := arrow.NewSchema([]arrow.Field{
		{Name: "top_iv", Type: arrow.FixedWidthTypes.MonthDayNanoInterval, Nullable: true},
		{Name: "arr", Type: arrow.ListOf(st), Nullable: true},
	}, nil)

	rb := array.NewRecordBuilder(mem, sc)
	defer rb.Release()

	rb.Field(0).(*array.MonthDayNanoIntervalBuilder).Append(arrow.MonthDayNanoInterval{Months: -14, Days: 0, Nanoseconds: 0})
	rb.Field(0).(*array.MonthDayNanoIntervalBuilder).AppendNull()

	lb := rb.Field(1).(*array.ListBuilder)
	sb := lb.ValueBuilder().(*array.StructBuilder)
	lb.Append(true)
	sb.Append(true)
	sb.FieldBuilder(0).(*array.MonthDayNanoIntervalBuilder).Append(arrow.MonthDayNanoInterval{Months: 1, Days: 2, Nanoseconds: 500_000_000})
	lb.Append(true)

	rec := rb.NewRecordBatch()
	defer rec.Release()

	var buf bytes.Buffer
	w, err := NewRecordWriter(&buf, Parquet, sc)
	if err != nil {
		t.Fatalf("NewRecordWriter: %v", err)
	}
	if err = w.Write(rec); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err = w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	pf, err := file.NewParquetReader(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	fr, err := pqarrow.NewFileReader(pf, pqarrow.ArrowReadProperties{}, memory.NewGoAllocator())
	if err != nil {
		t.Fatal(err)
	}
	tbl, err := fr.ReadTable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tbl.Release()

	gotTop := tbl.Column(0).Data().Chunk(0).(*array.String).Value(0)
	if gotTop != "-1-2 0 0:0:0" {
		t.Errorf("top_iv[0] = %q, want %q", gotTop, "-1-2 0 0:0:0")
	}
	if !tbl.Column(0).Data().Chunk(0).IsNull(1) {
		t.Error("top_iv[1] should be null")
	}
	gotNested := tbl.Column(1).Data().Chunk(0).(*array.List).ListValues().(*array.Struct).Field(0).(*array.String).Value(0)
	if gotNested != "0-1 2 0:0:0.500" {
		t.Errorf("arr[0][0].iv = %q, want %q", gotNested, "0-1 2 0:0:0.500")
	}
}

// TestCSVJSONCellsNullStructIsEmpty: with JSON cells, a NULL STRUCT is an
// empty CSV field like any other NULL.
func TestCSVJSONCellsNullStructIsEmpty(t *testing.T) {
	fs := []results.Field{
		{Name: "null_int", Type: results.TypeInt64},
		{Name: "null_json", Type: results.TypeJSON},
		{Name: "null_struct", Type: results.TypeStruct, Fields: []results.Field{{Name: "a", Type: results.TypeString}}},
	}
	var csvBuf bytes.Buffer
	cw, err := NewRowWriter(&csvBuf, CSV, fs, Options{CSVNesting: CSVJSONCells})
	if err != nil {
		t.Fatal(err)
	}
	if err = cw.WriteRows([][]any{{nil, nil, nil}}); err != nil {
		t.Fatal(err)
	}
	if err = cw.Close(); err != nil {
		t.Fatal(err)
	}
	recs, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if recs[1][2] != "" {
		t.Fatalf("CSVJSONCells SQL NULL struct wrote %q, want empty CSV NULL \"\" (matching NULL json=%q, NULL int=%q)",
			recs[1][2], recs[1][1], recs[1][0])
	}
}
