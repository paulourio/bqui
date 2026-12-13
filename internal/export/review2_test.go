package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"testing"
	"unicode/utf8"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"

	"github.com/paulourio/bqui/internal/results"
)

func csvRecords(t *testing.T, fs []results.Field, rows [][]any) [][]string {
	t.Helper()

	var buf bytes.Buffer

	w, err := NewRowWriter(&buf, CSV, fs, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err = w.WriteRows(rows); err != nil {
		t.Fatal(err)
	}

	if err = w.Close(); err != nil {
		t.Fatal(err)
	}

	recs, err := csv.NewReader(bytes.NewReader(buf.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("read back %q: %v", buf.String(), err)
	}

	return recs
}

// TestCSVLoneEmptyField: a one-column row holding NULL, "" or an empty
// array is written as "" so a CSV reader keeps it; with two columns the
// same rows read back as before (control).
func TestCSVLoneEmptyField(t *testing.T) {
	recs := csvRecords(t, []results.Field{{Name: "s", Type: results.TypeString}}, [][]any{{nil}, {""}, {"hello"}, {nil}})
	if len(recs) != 5 {
		t.Errorf("one STRING column: %d records %q, want 5 (header + 4 rows)", len(recs), recs)
	}

	recs = csvRecords(t, []results.Field{{Name: "a", Type: results.TypeString, Repeated: true}}, [][]any{{[]any{}}, {[]any{"x"}}, {nil}})
	if len(recs) != 4 {
		t.Errorf("one ARRAY column: %d records %q, want 4 (header + 3 rows)", len(recs), recs)
	}

	recs = csvRecords(t, []results.Field{{Name: "s", Type: results.TypeString}, {Name: "n", Type: results.TypeInt64}}, [][]any{{nil, nil}, {"", int64(1)}})
	if len(recs) != 3 || recs[1][0] != "" || recs[1][1] != "" {
		t.Errorf("control: two columns read back %q", recs)
	}
}

// TestParquetEmptyStruct: a STRUCT<> column, top level or in a struct,
// is written as a STRING "{}" with NULL kept; a struct with fields stays
// a struct (control).
func TestParquetEmptyStruct(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	inner := arrow.StructOf(arrow.Field{Name: "e", Type: arrow.StructOf(), Nullable: true}, arrow.Field{Name: "x", Type: arrow.PrimitiveTypes.Int64, Nullable: true})
	sc := arrow.NewSchema([]arrow.Field{
		{Name: "id", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "empty_s", Type: arrow.StructOf(), Nullable: true},
		{Name: "outer", Type: inner, Nullable: true},
	}, nil)

	rb := array.NewRecordBuilder(mem, sc)
	defer rb.Release()

	rb.Field(0).(*array.Int64Builder).AppendValues([]int64{1, 2}, nil)
	rb.Field(1).(*array.StructBuilder).AppendValues([]bool{true, false})

	ob := rb.Field(2).(*array.StructBuilder)
	ob.AppendValues([]bool{true, true})
	ob.FieldBuilder(0).(*array.StructBuilder).AppendValues([]bool{false, true})
	ob.FieldBuilder(1).(*array.Int64Builder).AppendValues([]int64{7, 8}, nil)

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

	top, ok := tbl.Column(1).Data().Chunk(0).(*array.String)
	if !ok || top.Value(0) != "{}" || !top.IsNull(1) {
		t.Errorf("empty_s = %v, want [\"{}\" null]", tbl.Column(1).Data().Chunk(0))
	}

	outer, ok := tbl.Column(2).Data().Chunk(0).(*array.Struct)
	if !ok {
		t.Fatalf("outer is %s, want a struct", tbl.Column(2).DataType())
	}

	if e, ok := outer.Field(0).(*array.String); !ok || !e.IsNull(0) || e.Value(1) != "{}" {
		t.Errorf("outer.e = %v, want [null \"{}\"]", outer.Field(0))
	}

	if x := outer.Field(1).(*array.Int64); x.Value(1) != 8 {
		t.Errorf("control: outer.x = %v", x)
	}
}

// TestNDJSONInvalidUTF8InJSON: a JSON value holding invalid UTF-8 is
// written with U+FFFD per bad byte, as a STRING cell is; valid JSON is
// written compact and unchanged (control).
func TestNDJSONInvalidUTF8InJSON(t *testing.T) {
	fs := []results.Field{{Name: "j", Type: results.TypeJSON}, {Name: "s", Type: results.TypeString}}

	var buf bytes.Buffer

	w, err := NewRowWriter(&buf, NDJSON, fs, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err = w.WriteRows([][]any{{"{\"k\": \"\xff\xfe\"}", "a\xffb"}, {`{"k": "olá"}`, "ok"}}); err != nil {
		t.Fatal(err)
	}

	_ = w.Close()

	want := "{\"j\":{\"k\":\"��\"},\"s\":\"a�b\"}\n{\"j\":{\"k\":\"olá\"},\"s\":\"ok\"}\n"
	if got := buf.String(); !utf8.ValidString(got) || got != want {
		t.Errorf("NDJSON = %q, want %q", got, want)
	}
}
