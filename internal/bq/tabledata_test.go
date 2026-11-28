package bq

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"google.golang.org/api/option"
)

// ListRowsRaw sends tabledata.list (free, no job) and keeps the rows raw,
// like ResultPageRaw.
func TestListRowsRaw(t *testing.T) {
	var (
		path  string
		query url.Values
		auth  string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, query, auth = r.URL.Path, r.URL.Query(), r.Header.Get("Authorization")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"bigquery#tableDataList","etag":"e","totalRows":"12","pageToken":"tok2","rows":[` + rowJSON + `]}`))
	}))
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok-rows", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/")},
	})
	if err != nil {
		t.Fatal(err)
	}

	page, err := c.ListRowsRaw(context.Background(), TableRef{Project: "pub", Dataset: "d", Table: "t$20240101"}, "tok1", 100)
	if err != nil {
		t.Fatal(err)
	}

	if path != "/bigquery/v2/projects/pub/datasets/d/tables/t$20240101/data" || auth != "Bearer tok-rows" {
		t.Errorf("request %s (auth %q)", path, auth)
	}

	if query.Get("maxResults") != "100" || query.Get("pageToken") != "tok1" || query.Get("formatOptions.useInt64Timestamp") != "true" {
		t.Errorf("query = %v", query)
	}

	_, n, err := SplitRows(page.Rows, 1<<20, 1<<20)
	if err != nil || n != 1 || page.PageToken != "tok2" || page.TotalRows != 12 {
		t.Fatalf("page: %d rows (%v), token %q, total %d", n, err, page.PageToken, page.TotalRows)
	}
}
