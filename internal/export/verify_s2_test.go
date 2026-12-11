package export

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"

	"github.com/paulourio/bqui/internal/results"
)

func TestRepro_S2_3_ParquetFailsOnBigQueryInterval(t *testing.T) {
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

func TestRepro_S2_13_CSVJSONCellsNullStructWritesLiteralNull(t *testing.T) {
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

func TestRepro_S2_14_XLSXTableHeaderTruncationDesyncsTableXML(t *testing.T) {
	lim := xlsxLimits{rows: MaxSheetRows, bytes: maxSheetBytes, cellChars: 10}
	tfs := []results.Field{
		{Name: "long_column_alpha", Type: results.TypeInt64},
		{Name: "long_column_beta", Type: results.TypeInt64},
	}
	var xBuf bytes.Buffer
	xw, err := newXLSXWith(&xBuf, tfs, Options{Table: true}, lim)
	if err != nil {
		t.Fatal(err)
	}
	if err = xw.WriteRows([][]any{{int64(1), int64(2)}}); err != nil {
		t.Fatal(err)
	}
	if err = xw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(xBuf.Bytes()), int64(xBuf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		parts[f.Name] = string(b)
	}
	if strings.Count(parts["xl/worksheets/sheet1.xml"], ">long_colu…</t>") > 1 ||
		strings.Contains(parts["xl/tables/table1.xml"], `name="long_column_alpha"`) {
		t.Fatalf("XLSX Table header collision and table1.xml desync:\nsheet1.xml row 1 has duplicate 'long_colu…' while table1.xml has untruncated names:\n%s",
			parts["xl/tables/table1.xml"])
	}
	if !strings.Contains(parts["xl/tables/table1.xml"], `name="long_colu…"`) ||
		!strings.Contains(parts["xl/tables/table1.xml"], `name="long_col…2"`) {
		t.Fatalf("table1.xml headers did not match truncated deduplicated sheet headers:\n%s", parts["xl/tables/table1.xml"])
	}
}
