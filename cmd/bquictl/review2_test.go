package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// queryServer answers every query with schema and rows (REST JSON).
func queryServer(t *testing.T, schema, rows string) *bq.Client {
	t.Helper()

	return testBQClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/projects/proj/queries") {
			_, _ = w.Write([]byte(`{"kind":"bigquery#queryResponse","jobComplete":true,"totalRows":"1","schema":` + schema +
				`,"rows":` + rows + `,"statementType":"SELECT"}`))

			return
		}

		http.NotFound(w, r)
	})
}

// TestRunQueryFlushError: output under the write buffer that cannot be
// flushed fails the command instead of exiting 0.
func TestRunQueryFlushError(t *testing.T) {
	c := queryServer(t, `{"fields":[{"name":"n","type":"INTEGER"}]}`, `[{"f":[{"v":"42"}]}]`)

	var errBuf bytes.Buffer
	if err := runQuery(context.Background(), &globals{stdout: failingWriter{}, stderr: &errBuf}, c, []string{"SELECT 42"}); err == nil {
		t.Error("runQuery to a failing writer returned nil")
	}

	var out bytes.Buffer
	if err := runQuery(context.Background(), &globals{stdout: &out, stderr: &errBuf}, c, []string{"SELECT 42"}); err != nil || out.String() != "{\"n\":\"42\"}\n" {
		t.Errorf("control: %v, %q", err, out.String())
	}
}

// TestRunQueryConsoleEncoding: query prints rows as the GUI copies them
// (results.AppendRowJSON), byte for byte as before the bq copy went.
func TestRunQueryConsoleEncoding(t *testing.T) {
	schema := `{"fields":[{"name":"id","type":"INTEGER"},{"name":"score","type":"FLOAT"},{"name":"ok","type":"BOOLEAN"},` +
		`{"name":"blob","type":"BYTES"},{"name":"ts","type":"TIMESTAMP"},{"name":"amount","type":"NUMERIC"},{"name":"doc","type":"JSON"},` +
		`{"name":"customer","type":"RECORD","fields":[{"name":"name","type":"STRING"},{"name":"tier","type":"STRING"}]},` +
		`{"name":"items","type":"RECORD","mode":"REPEATED","fields":[{"name":"sku","type":"STRING"},{"name":"tags","type":"STRING","mode":"REPEATED"}]}]}`
	rows := `[{"f":[{"v":"1001"},{"v":"NaN"},{"v":"true"},{"v":"AQID"},{"v":"1704164645123456"},{"v":"12.500000000"},` +
		`{"v":"{\"a\": [1, 2]}"},{"v":{"f":[{"v":"Ana"},{"v":null}]}},` +
		`{"v":[{"v":{"f":[{"v":"A-1"},{"v":[{"v":"x"},{"v":"y"}]}]}},{"v":{"f":[{"v":"B-7"},{"v":[]}]}}]}]}]`
	want := `{"id":"1001","score":"NaN","ok":true,"blob":"AQID","ts":"2024-01-02 03:04:05.123456 UTC",` +
		`"amount":"12.500000000","doc":{"a":[1,2]},"customer":{"name":"Ana","tier":null},` +
		`"items":[{"sku":"A-1","tags":["x","y"]},{"sku":"B-7","tags":[]}]}` + "\n"

	var out, errBuf bytes.Buffer
	if err := runQuery(context.Background(), &globals{stdout: &out, stderr: &errBuf}, queryServer(t, schema, rows), []string{"SELECT 1"}); err != nil {
		t.Fatal(err)
	}

	if out.String() != want {
		t.Errorf("output\n got %s\nwant %s", out.String(), want)
	}
}

// TestRestFieldsEmptyEntry: a nil schema entry is refused, not a panic
// or shifted columns.
func TestRestFieldsEmptyEntry(t *testing.T) {
	if _, err := restFields([]*bigquery.TableFieldSchema{{Name: "a", Type: "STRING"}, nil}); err == nil {
		t.Error("a nil field was accepted")
	}

	if f, err := restFields([]*bigquery.TableFieldSchema{{Name: "a", Type: "STRING"}}); err != nil || len(f) != 1 {
		t.Errorf("control: %v, %v", f, err)
	}
}

// TestParseJobArg: the project is everything before the last ":", so a
// domain-scoped project stays whole.
func TestParseJobArg(t *testing.T) {
	for _, c := range []struct {
		arg  string
		want bq.JobRef
	}{
		{"example.com:proj:US.job_123", bq.JobRef{Project: "example.com:proj", Location: "US", JobID: "job_123"}},
		{"example.com:proj:job_123", bq.JobRef{Project: "example.com:proj", Location: "EU", JobID: "job_123"}},
		{"p:asia-northeast1.job_1", bq.JobRef{Project: "p", Location: "asia-northeast1", JobID: "job_1"}},
		{"job_9", bq.JobRef{Project: "def", Location: "EU", JobID: "job_9"}},
	} {
		if got := parseJobArg(c.arg, "def", "EU"); got != c.want {
			t.Errorf("parseJobArg(%q) = %+v, want %+v", c.arg, got, c.want)
		}
	}

	var gotPath, gotLocation string

	c := testBQClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotLocation = strings.TrimPrefix(r.URL.Path, "/bigquery/v2"), r.URL.Query().Get("location")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(bigquery.Job{JobReference: &bigquery.JobReference{ProjectId: "example.com:proj", Location: "US", JobId: "job_123"}})
	})

	var out, errBuf bytes.Buffer
	_ = runJob(context.Background(), &globals{stdout: &out, stderr: &errBuf}, c, []string{"example.com:proj:US.job_123"})

	if gotPath != "/projects/example.com:proj/jobs/job_123" || gotLocation != "US" {
		t.Errorf("job request %q location %q", gotPath, gotLocation)
	}
}

// TestReadRecordJSON: read prints Storage records as query prints REST
// rows: INT64 past 2^53 as a string, columns typed by the table schema in
// the session's order.
func TestReadRecordJSON(t *testing.T) {
	mem := memory.NewGoAllocator()
	cols := arrow.NewSchema([]arrow.Field{
		{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "id", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	}, nil)

	b := array.NewRecordBuilder(mem, cols)
	defer b.Release()

	b.Field(0).(*array.StringBuilder).AppendValues([]string{"alice", "bob"}, nil)
	b.Field(1).(*array.Int64Builder).AppendValues([]int64{9007199254740993, 9007199254740995}, nil)

	rec := b.NewRecordBatch()
	defer rec.Release()

	table := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "ID", Type: "INTEGER"}, {Name: "name", Type: "STRING"}, {Name: "extra", Type: "DATE"}}}

	fields, err := sessionFields(table, cols)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := writeRecordJSON(&out, fields, rec); err != nil {
		t.Fatal(err)
	}

	want := "{\"name\":\"alice\",\"ID\":\"9007199254740993\"}\n{\"name\":\"bob\",\"ID\":\"9007199254740995\"}\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}

	// The same row through the query path prints the same line (control).
	if line := string(results.AppendRowJSON(nil, fields, []any{"alice", int64(9007199254740993)})) + "\n"; !strings.HasPrefix(want, line) {
		t.Errorf("query path %q", line)
	}

	if _, err := sessionFields(table, arrow.NewSchema([]arrow.Field{{Name: "nope", Type: arrow.BinaryTypes.String}}, nil)); err == nil {
		t.Error("a column missing from the table schema was accepted")
	}
}
