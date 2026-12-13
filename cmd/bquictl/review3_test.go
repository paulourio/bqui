package main

import (
	"bytes"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	bigquery "google.golang.org/api/bigquery/v2"
)

// TestReadNestedFields: read -fields s.x, a.y gives Arrow structs with
// only the selected fields; the REST schema is narrowed to them, also in
// a repeated struct, so the records decode; a field the table lacks is
// refused (control).
func TestReadNestedFields(t *testing.T) {
	mem := memory.NewGoAllocator()
	sx := arrow.StructOf(arrow.Field{Name: "x", Type: arrow.PrimitiveTypes.Int64, Nullable: true})
	ay := arrow.ListOf(arrow.StructOf(arrow.Field{Name: "y", Type: arrow.BinaryTypes.String, Nullable: true}))
	cols := arrow.NewSchema([]arrow.Field{{Name: "s", Type: sx, Nullable: true}, {Name: "a", Type: ay, Nullable: true}}, nil)

	b := array.NewRecordBuilder(mem, cols)
	defer b.Release()

	sb := b.Field(0).(*array.StructBuilder)
	sb.Append(true)
	sb.FieldBuilder(0).(*array.Int64Builder).Append(7)

	lb := b.Field(1).(*array.ListBuilder)
	lb.Append(true)

	eb := lb.ValueBuilder().(*array.StructBuilder)
	eb.Append(true)
	eb.FieldBuilder(0).(*array.StringBuilder).Append("q")

	rec := b.NewRecordBatch()
	defer rec.Release()

	table := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "s", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{{Name: "w", Type: "STRING"}, {Name: "x", Type: "INTEGER"}, {Name: "z", Type: "DATE"}}},
		{Name: "a", Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{{Name: "y", Type: "STRING"}, {Name: "v", Type: "BOOL"}}},
	}}

	fields, err := sessionFields(table, cols)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := writeRecordJSON(&out, fields, rec); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if want := "{\"s\":{\"x\":\"7\"},\"a\":[{\"y\":\"q\"}]}\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}

	missing := arrow.NewSchema([]arrow.Field{{Name: "s", Type: arrow.StructOf(arrow.Field{Name: "nope", Type: arrow.PrimitiveTypes.Int64})}}, nil)
	if _, err := sessionFields(table, missing); err == nil {
		t.Error("control: a struct field the table lacks was accepted")
	}
}
