//go:build darwin

package ui

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
)

// storageProbeBackend answers every query with a result kept in a table
// (as a large BigQuery result is), whose rows the runner reads over the
// Storage Read API.
type storageProbeBackend struct {
	schema *bigquery.TableSchema
	rows   int
}

func (b *storageProbeBackend) Query(context.Context, bq.QueryRequest) (*bq.QueryResult, error) {
	return &bq.QueryResult{
		Statement:   "SELECT",
		Schema:      b.schema,
		TotalRows:   uint64(b.rows),
		RowsSkipped: true,
		Job:         &bq.JobRef{Project: "probe", JobID: "probe-job", Location: "US"},
		Destination: &bq.TableRef{Project: "probe", Dataset: "_anon", Table: "wide"},
	}, nil
}

func (*storageProbeBackend) CancelJob(context.Context, bq.JobRef) error { return nil }

func (*storageProbeBackend) ResultPage(context.Context, bq.JobRef, string, int64) (*bigquery.GetQueryResultsResponse, error) {
	return &bigquery.GetQueryResultsResponse{}, nil
}

// storageProbe returns a query backend whose results hold rows rows
// shaped as shape, and the opener that reads them over a fake Storage
// Read server building each batch when asked.
func storageProbe(t *testing.T, shape scrollProbeShape, rows int) (*storageProbeBackend, app.StorageOpener) {
	t.Helper()

	restTypes := shape.types
	if len(restTypes) == 0 {
		restTypes = []string{"FLOAT", "INTEGER", "NUMERIC"}
	}

	arrowType := map[string]arrow.DataType{
		"FLOAT": arrow.PrimitiveTypes.Float64, "INTEGER": arrow.PrimitiveTypes.Int64,
		"NUMERIC": &arrow.Decimal128Type{Precision: 38, Scale: 9},
	}

	fields := []*bigquery.TableFieldSchema{{Name: "id", Type: "INTEGER"}, {Name: "name", Type: "STRING"}}
	afields := []arrow.Field{
		{Name: "id", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
	}

	for j := range shape.cols {
		name := "metric_" + strconv.Itoa(j)
		typ := restTypes[j%len(restTypes)]
		fields = append(fields, &bigquery.TableFieldSchema{Name: name, Type: typ})
		afields = append(afields, arrow.Field{Name: name, Type: arrowType[typ], Nullable: true})
	}

	structFields := []arrow.Field{
		{Name: "k", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "v", Type: arrow.PrimitiveTypes.Float64, Nullable: true},
		{Name: "label", Type: arrow.BinaryTypes.String, Nullable: true},
	}
	rowBytes := 8 * (shape.cols + 2)

	for j, nc := range shape.nested {
		name := "nested_" + strconv.Itoa(j)

		switch nc.kind {
		case "floats":
			fields = append(fields, &bigquery.TableFieldSchema{Name: name, Type: "FLOAT", Mode: "REPEATED"})
			afields = append(afields, arrow.Field{Name: name, Type: arrow.ListOf(arrow.PrimitiveTypes.Float64)})
			rowBytes += 6 * nc.n
		case "structs":
			fields = append(fields, &bigquery.TableFieldSchema{Name: name, Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{
				{Name: "k", Type: "INTEGER"}, {Name: "v", Type: "FLOAT"}, {Name: "label", Type: "STRING"},
			}})
			afields = append(afields, arrow.Field{Name: name, Type: arrow.ListOf(arrow.StructOf(structFields...))})
			rowBytes += 30 * nc.n
		case "text":
			fields = append(fields, &bigquery.TableFieldSchema{Name: name, Type: "STRING"})
			afields = append(afields, arrow.Field{Name: name, Type: arrow.BinaryTypes.String, Nullable: true})
			rowBytes += nc.n
		default:
			t.Fatalf("probe column kind %q", nc.kind)
		}
	}

	sc := arrow.NewSchema(afields, nil)

	schemaMsg, err := bqstorage.EncodeSchema(sc)
	if err != nil {
		t.Fatal(err)
	}

	batch := func(start, n int) ([]byte, error) {
		bld := array.NewRecordBuilder(memory.DefaultAllocator, sc)
		defer bld.Release()

		for i := start; i < start+n; i++ {
			bld.Field(0).(*array.Int64Builder).Append(int64(i))
			bld.Field(1).(*array.StringBuilder).Append("row-" + strconv.Itoa(i))

			for j := range shape.cols {
				h := uint32(i*2654435761) ^ uint32(j*40503)
				h ^= h >> 13
				h *= 0x5bd1e995

				fb := bld.Field(2 + j)
				if float64(h%1000) < shape.nullRate*1000 {
					fb.AppendNull()

					continue
				}

				switch b := fb.(type) {
				case *array.Float64Builder:
					b.Append(float64(h%1000000) / 997.0)
				case *array.Int64Builder:
					b.Append(int64(h % 10000000))
				case *array.Decimal128Builder:
					b.Append(decimal128.FromI64(int64(h%100000)*1_000_000_000 + int64(h%100)*10_000_000))
				}
			}

			for j, nc := range shape.nested {
				appendProbeNested(bld.Field(2+shape.cols+j), nc, i, j)
			}
		}

		rec := bld.NewRecordBatch()
		defer rec.Release()

		return bqstorage.EncodeBatch(schemaMsg, rec)
	}

	// About 2 MB a batch, under gRPC's 4 MB message limit, as BigQuery
	// sends wide rows in smaller batches.
	batchRows := max(1, 4_000_000/rowBytes)

	counts := make([]int64, 0, rows/batchRows+1)
	for start := 0; start < rows; start += batchRows {
		counts = append(counts, int64(min(batchRows, rows-start)))
	}

	fake, client, err := bqstorage.NewFake(func(bqstorage.Table) (bqstorage.FakeTable, bool) {
		return bqstorage.FakeTable{Schema: schemaMsg, BatchRows: counts, Batch: func(i int) ([]byte, error) {
			return batch(i*batchRows, int(counts[i]))
		}}, true
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(fake.Close)

	return &storageProbeBackend{schema: &bigquery.TableSchema{Fields: fields}, rows: rows},
		app.NewStorageOpener(client, func() string { return "probe" })
}

// appendProbeNested appends row i's value of nested column j.
func appendProbeNested(fb array.Builder, nc probeNested, i, j int) {
	h := uint32(i*2654435761) ^ uint32(j*7919+1)
	h ^= h >> 15
	h *= 0x5bd1e995

	switch nc.kind {
	case "floats":
		lb := fb.(*array.ListBuilder)
		vb := lb.ValueBuilder().(*array.Float64Builder)
		n := nc.n/2 + int(h)%(nc.n/2+1)

		lb.Append(true)

		for k := range n {
			vb.Append(float64((int(h)+k*7919)%1000003) / 101.0)
		}
	case "structs":
		lb := fb.(*array.ListBuilder)
		sb := lb.ValueBuilder().(*array.StructBuilder)
		kb := sb.FieldBuilder(0).(*array.Int64Builder)
		vb := sb.FieldBuilder(1).(*array.Float64Builder)
		tb := sb.FieldBuilder(2).(*array.StringBuilder)
		n := nc.n/2 + int(h)%(nc.n/2+1)

		lb.Append(true)

		for k := range n {
			sb.Append(true)
			kb.Append(int64(k))
			vb.Append(float64((int(h)+k*31)%100003) / 7.0)
			tb.Append("item-" + strconv.Itoa(k) + "-" + strconv.FormatUint(uint64(h), 36))
		}
	case "text":
		b := make([]byte, nc.n)
		for k := range b {
			b[k] = 'a' + byte((int(h)+k*13)%26)
			if k%80 == 79 {
				b[k] = ' '
			}
		}

		fb.(*array.StringBuilder).Append(string(b))
	}
}

// scrollProbeStorageRun starts a run of rows rows shaped as shape, read
// over the Storage Read API (storageProbe), and returns it once its first
// window is in.
func scrollProbeStorageRun(t *testing.T, shape scrollProbeShape, rows int) *app.Run {
	t.Helper()

	backend, opener := storageProbe(t, shape, rows)
	runner := app.NewRunner(app.RunnerOptions{
		Backend:  backend,
		Storage:  opener,
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT id, name FROM wide"})

	t.Cleanup(run.Close)

	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		s := run.Snapshot()
		if s.Err != nil {
			t.Fatalf("storage run: %v", s.Err)
		}

		if s.Grid != nil {
			if n, _, _ := s.Grid.Size(); n >= app.DefaultFetchWindow || !s.More && s.State == app.RunDone {
				return run
			}
		}

		time.Sleep(20 * time.Millisecond)
	}

	t.Fatal("storage run: no first window after 2 minutes")

	return nil
}
