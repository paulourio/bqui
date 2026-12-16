package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"runtime"
	"strconv"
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

func TestFlattenBeyondDisplayLimit(t *testing.T) {
	fields := []results.Field{{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
		{Name: "values", Type: results.TypeString, Repeated: true},
	}}}
	for _, n := range []int{results.MaxLinesPerRow, results.MaxLinesPerRow + 1} {
		values := make([]any, n-1)
		for i := range values {
			values[i] = "first"
		}
		row := []any{[]any{[]any{values}, []any{[]any{"last"}}}}
		for _, format := range []Format{CSV, XLSX} {
			var buf bytes.Buffer
			w, err := NewRowWriter(&buf, format, fields, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err := w.WriteRows([][]any{row}); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if format == CSV {
				records, err := csv.NewReader(&buf).ReadAll()
				if err != nil || len(records) != n+1 || records[n][0] != "last" {
					t.Fatalf("CSV lines=%d want %d plus header: %v", len(records), n, err)
				}
			} else {
				sheet := readSheet(t, buf.Bytes())
				if len(sheet) != n+1 || sheet[n].Cells[0].value() != "last" {
					t.Fatalf("XLSX lines=%d want %d plus header", len(sheet), n)
				}
			}
		}
	}
}

func TestXLSXTallFirstRowRejected(t *testing.T) {
	fields := []results.Field{{Name: "items", Type: results.TypeString, Repeated: true}}
	for _, n := range []int{MaxSheetRows, MaxSheetRows + 1} {
		items := make([]any, n)
		for i := range items {
			items[i] = "x"
		}

		var buf bytes.Buffer
		w, err := NewRowWriter(&buf, XLSX, fields, Options{})
		if err != nil {
			t.Fatal(err)
		}

		werr := w.WriteRows([][]any{{items}})
		var sf *SheetFullError
		if werr == nil || errors.As(werr, &sf) {
			t.Errorf("n=%d: XLSX WriteRows returned %v (SheetFull=%v), want fatal non-SheetFullError", n, werr, errors.As(werr, &sf))
		}
	}
}

func TestXLSXTallSecondRowTruncatesPreservingEarlierRows(t *testing.T) {
	fields := []results.Field{{Name: "items", Type: results.TypeString, Repeated: true}}
	first := []any{"r0-a", "r0-b"}
	second := make([]any, MaxSheetRows)
	for i := range second {
		second[i] = "r1"
	}

	t.Run("same-batch", func(t *testing.T) {
		var buf bytes.Buffer
		w, err := NewRowWriter(&buf, XLSX, fields, Options{})
		if err != nil {
			t.Fatal(err)
		}

		werr := w.WriteRows([][]any{{first}, {second}})
		var sf *SheetFullError
		if !errors.As(werr, &sf) || sf.Rows != 1 {
			t.Fatalf("WriteRows([2-line, %d-line]) = %v, want SheetFullError{Rows: 1}", len(second), werr)
		}

		if err = w.Close(); err != nil {
			t.Fatal(err)
		}

		sheet := readSheet(t, buf.Bytes())
		if len(sheet) != 3 || sheet[1].Cells[0].value() != "r0-a" || sheet[2].Cells[0].value() != "r0-b" {
			t.Fatalf("sheet rows = %d, want header + 2 lines from row 0", len(sheet))
		}
	})

	t.Run("second-batch", func(t *testing.T) {
		var buf bytes.Buffer
		w, err := NewRowWriter(&buf, XLSX, fields, Options{})
		if err != nil {
			t.Fatal(err)
		}

		if err = w.WriteRows([][]any{{first}}); err != nil {
			t.Fatal(err)
		}

		werr := w.WriteRows([][]any{{second}})
		var sf *SheetFullError
		if !errors.As(werr, &sf) || sf.Rows != 0 {
			t.Fatalf("second WriteRows([%d-line]) = %v, want SheetFullError{Rows: 0}", len(second), werr)
		}

		if err = w.Close(); err != nil {
			t.Fatal(err)
		}

		sheet := readSheet(t, buf.Bytes())
		if len(sheet) != 3 || sheet[1].Cells[0].value() != "r0-a" || sheet[2].Cells[0].value() != "r0-b" {
			t.Fatalf("sheet rows = %d, want header + 2 lines from row 0", len(sheet))
		}
	})
}

func TestExportLowercaseStructTypeDoesNotPanic(t *testing.T) {
	for _, kind := range []string{"struct", "record"} {
		for _, repeated := range []bool{false, true} {
			fs := []results.Field{{
				Name:     "meta",
				Type:     kind,
				Repeated: repeated,
				Fields: []results.Field{
					{Name: "a", Type: results.TypeString},
					{Name: "b", Type: results.TypeInt64},
				},
			}}

			var row []any
			if repeated {
				row = []any{[]any{[]any{"x", int64(1)}, []any{"y", int64(2)}}}
			} else {
				row = []any{[]any{"x", int64(1)}}
			}

			for _, format := range []Format{CSV, XLSX, NDJSON} {
				var buf bytes.Buffer
				w, err := NewRowWriter(&buf, format, fs, Options{})
				if err != nil {
					t.Fatal(err)
				}
				if err = w.WriteRows([][]any{row}); err != nil {
					t.Fatalf("kind=%q repeated=%v format=%s WriteRows: %v", kind, repeated, format, err)
				}
				if err = w.Close(); err != nil {
					t.Fatalf("kind=%q repeated=%v format=%s Close: %v", kind, repeated, format, err)
				}
				if buf.Len() == 0 {
					t.Fatalf("kind=%q repeated=%v format=%s wrote empty output", kind, repeated, format)
				}
			}
		}
	}
}

func TestWindowStraddlingNestedStructs4096And8192(t *testing.T) {
	// Outer ARRAY<STRUCT<id INT64, tags ARRAY<STRING>, extra ARRAY<INT64>>>:
	// - Elem 0: tags has exactly 4,096 items (ends on window 0 boundary!) while
	//   sibling extra has 4,100 items (straddles 4,096 into window 1).
	// - Elem 1 (starts at line 4,100): tags has 4,095 items (4,100..8,194,
	//   straddling 8,192 into window 2) while extra has 2 items (4,100..4,101).
	// - Elem 2 (starts at line 8,195): tags has 3 items (8,195..8,197), extra empty.
	fs := []results.Field{
		{Name: "top", Type: results.TypeString},
		{Name: "outer", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
			{Name: "id", Type: results.TypeInt64},
			{Name: "tags", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
				{Name: "v", Type: results.TypeString, Repeated: true},
			}},
			{Name: "extra", Type: results.TypeInt64, Repeated: true},
		}},
	}

	makeTagElems := func(prefix string, n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = []any{[]any{prefix + strconv.Itoa(i)}}
		}
		return out
	}
	makeInts := func(base, n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = int64(base + i)
		}
		return out
	}

	row := []any{
		"head",
		[]any{
			[]any{int64(10), makeTagElems("e0_", 4096), makeInts(1000, 4100)},
			[]any{int64(20), makeTagElems("e1_", 4095), makeInts(2000, 2)},
			[]any{int64(30), makeTagElems("e2_", 3), []any{}},
		},
	}

	const wantDataLines = 4100 + 4095 + 3 // 8,198

	var csvBuf bytes.Buffer
	cw, err := NewRowWriter(&csvBuf, CSV, fs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = cw.WriteRows([][]any{row}); err != nil {
		t.Fatal(err)
	}
	if err = cw.Close(); err != nil {
		t.Fatal(err)
	}

	recs, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != wantDataLines+1 {
		t.Fatalf("CSV lines = %d, want %d", len(recs), wantDataLines+1)
	}

	checks := []struct {
		line int // 0-based data line (recs[line+1])
		want [4]string
	}{
		{0, [4]string{"head", "10", "e0_0", "1000"}},
		{4095, [4]string{"", "", "e0_4095", "5095"}},
		{4096, [4]string{"", "", "", "5096"}},
		{4099, [4]string{"", "", "", "5099"}},
		{4100, [4]string{"", "20", "e1_0", "2000"}},
		{4101, [4]string{"", "", "e1_1", "2001"}},
		{4102, [4]string{"", "", "e1_2", ""}},
		{8191, [4]string{"", "", "e1_4091", ""}},
		{8192, [4]string{"", "", "e1_4092", ""}},
		{8194, [4]string{"", "", "e1_4094", ""}},
		{8195, [4]string{"", "30", "e2_0", ""}},
		{8197, [4]string{"", "", "e2_2", ""}},
	}

	for _, tc := range checks {
		got := recs[tc.line+1]
		for c := range 4 {
			if got[c] != tc.want[c] {
				t.Errorf("CSV data line %d col %d = %q, want %q (full row %q)", tc.line, c, got[c], tc.want[c], got)
			}
		}
	}

	var xlsxBuf bytes.Buffer
	xw, err := NewRowWriter(&xlsxBuf, XLSX, fs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = xw.WriteRows([][]any{row}); err != nil {
		t.Fatal(err)
	}
	if err = xw.Close(); err != nil {
		t.Fatal(err)
	}

	if sheetRows, lastR := countRows(t, xlsxBuf.Bytes()); sheetRows != wantDataLines+1 || lastR != strconv.Itoa(wantDataLines+1) {
		t.Errorf("XLSX sheetRows=%d lastR=%q, want %d", sheetRows, lastR, wantDataLines+1)
	}
}

func TestNestedRepeatedStructLinearScaling200kLines(t *testing.T) {
	const scalarCols = 16
	const outerElems = 100_000 // 2 tags each = 200,000 flattened lines across 49 windows

	subFields := make([]results.Field, 0, scalarCols+1)
	tuple := make([]any, 0, scalarCols+1)
	for i := range scalarCols {
		subFields = append(subFields, results.Field{Name: "c" + strconv.Itoa(i), Type: results.TypeInt64})
		tuple = append(tuple, int64(i+1))
	}
	subFields = append(subFields, results.Field{Name: "tags", Type: results.TypeInt64, Repeated: true})
	tuple = append(tuple, []any{int64(100), int64(200)})

	fs := []results.Field{{
		Name:     "items",
		Type:     results.TypeStruct,
		Repeated: true,
		Fields:   subFields,
	}}

	elems := make([]any, outerElems)
	for i := range elems {
		elems[i] = tuple
	}

	cw := &lineCountWriter{}
	w, err := NewRowWriter(cw, CSV, fs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.WriteRows([][]any{{elems}}); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}

	if want := outerElems*2 + 1; cw.lines != want {
		t.Errorf("CSV lines = %d, want %d", cw.lines, want)
	}
}

func TestSparseRowMultiColumnBoundedMemory(t *testing.T) {
	const numCols = 32
	const numElems = MaxSheetRows

	subFields := make([]results.Field, numCols)
	sharedTuple := make([]any, numCols)
	for i := range numCols {
		subFields[i] = results.Field{Name: "c" + strconv.Itoa(i), Type: results.TypeInt64}
		sharedTuple[i] = int64(1)
	}

	fields := []results.Field{{
		Name:     "items",
		Type:     results.TypeStruct,
		Repeated: true,
		Fields:   subFields,
	}}

	elems := make([]any, numElems)
	for i := range elems {
		elems[i] = sharedTuple
	}
	row := []any{elems}

	sr := newSparseRow(fields, results.Leaves(fields))
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	lines := sr.countLines(row)
	for winStart := 0; winStart < lines; winStart += sparseWindowLines {
		sr.loadWindow(row, winStart, min(winStart+sparseWindowLines, lines))
	}

	runtime.GC()
	runtime.ReadMemStats(&after)

	var liveHeap int64
	if after.HeapAlloc > before.HeapAlloc {
		liveHeap = int64(after.HeapAlloc - before.HeapAlloc)
	}
	runtime.KeepAlive(&sr)

	const maxLiveBytes = 32 << 20
	if lines != numElems || liveHeap > maxLiveBytes {
		t.Errorf("windowed sparseRow (%d cols x %d items): lines=%d liveHeap=%d MiB (want < %d MiB)",
			numCols, numElems, lines, liveHeap>>20, maxLiveBytes>>20)
	}
}

func TestCSVLinesStreamsBeyondMaxSheetRows(t *testing.T) {
	fields := []results.Field{{Name: "items", Type: results.TypeString, Repeated: true}}

	half := make([]any, 600_000)
	for i := range half {
		half[i] = "a"
	}

	w1, err := NewRowWriter(io.Discard, CSV, fields, Options{CSVNesting: CSVLines})
	if err != nil {
		t.Fatal(err)
	}
	if err = w1.WriteRows([][]any{{half}, {half}}); err != nil {
		t.Fatalf("2x600k CSV rows failed: %v", err)
	}
	if err = w1.Close(); err != nil {
		t.Fatal(err)
	}

	tall := make([]any, MaxSheetRows+1)
	for i := range tall {
		tall[i] = "a"
	}
	tall[len(tall)-1] = "tail"

	cw := &lineCountWriter{}
	w2, err := NewRowWriter(cw, CSV, fields, Options{CSVNesting: CSVLines})
	if err != nil {
		t.Fatal(err)
	}
	if err = w2.WriteRows([][]any{{tall}}); err != nil {
		t.Fatalf("CSVLines rejected %d-line row: %v", len(tall), err)
	}
	if err = w2.Close(); err != nil {
		t.Fatal(err)
	}

	// 1 header line + (MaxSheetRows + 1) data lines.
	if want := MaxSheetRows + 2; cw.lines != want {
		t.Errorf("CSVLines wrote %d lines, want %d", cw.lines, want)
	}
}

type lineCountWriter struct {
	lines int
}

func (w *lineCountWriter) Write(p []byte) (int, error) {
	w.lines += bytes.Count(p, []byte{'\n'})

	return len(p), nil
}
