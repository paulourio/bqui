package bq

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"google.golang.org/api/option"
)

// firstPageBQ answers jobs.query without a job, with copies of rowJSON
// (the nested fixture row) inline.
type firstPageBQ struct{ body []byte }

func newFirstPageBQ(tb testing.TB, rows int) *firstPageBQ {
	tb.Helper()

	schema, err := json.Marshal(nestedSchema())
	if err != nil {
		tb.Fatal(err)
	}

	return &firstPageBQ{body: []byte(`{"kind":"bigquery#queryResponse","schema":{"fields":` + string(schema) +
		`},"totalRows":"` + strconv.Itoa(rows) + `","rows":` + string(fixtureChunk(rows)) + `,"jobComplete":true}`)}
}

func (f *firstPageBQ) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(f.body)
}

// BenchmarkQueryFirstPage runs Client.Query on a jobless answer of 1,000
// nested rows over httptest and decodes its first page, as the runner
// does for an inline result.
func BenchmarkQueryFirstPage(b *testing.B) {
	srv := httptest.NewServer(newFirstPageBQ(b, 1000))
	b.Cleanup(srv.Close)

	c, err := New(b.Context(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/")},
	})
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()

	for b.Loop() {
		res, err := c.Query(b.Context(), QueryRequest{SQL: "SELECT 1"})
		if err != nil {
			b.Fatal(err)
		}

		rows, err := NewRowDecoder(res.Schema.Fields).Decode(res.RawRows)
		if err != nil || len(rows) != 1000 {
			b.Fatalf("%d rows, %v", len(rows), err)
		}
	}
}
