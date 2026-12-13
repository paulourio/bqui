package bq

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"
)

// pageBody is a hand-written getQueryResults body: rows before schema,
// totalRows as a string, and an unread field.
const pageBody = `{"kind":"bigquery#getQueryResultsResponse","rows":[` + rowJSON + `,` + rowJSON + `],` +
	`"totalRows":"12","pageToken":"tok2","jobComplete":true,"etag":"x",` +
	`"schema":{"fields":[{"name":"id","type":"INTEGER"},{"name":"score","type":"FLOAT"},` +
	`{"name":"ok","type":"BOOLEAN"},{"name":"blob","type":"BYTES"},{"name":"ts","type":"TIMESTAMP"},` +
	`{"name":"amount","type":"NUMERIC"},{"name":"doc","type":"JSON"},` +
	`{"name":"customer","type":"RECORD","fields":[{"name":"name","type":"STRING"},{"name":"tier","type":"STRING"}]},` +
	`{"name":"items","type":"RECORD","mode":"REPEATED","fields":[{"name":"sku","type":"STRING"},` +
	`{"name":"tags","type":"STRING","mode":"REPEATED"}]}]}}`

// checkPageLikeGenerated compares a raw page with the generated client's
// decode of the same body followed by DecodeRows.
func checkPageLikeGenerated(t *testing.T, body []byte, page *RawPage) {
	t.Helper()

	var want bigquery.GetQueryResultsResponse
	if err := json.Unmarshal(body, &want); err != nil {
		t.Fatal(err)
	}

	if page.PageToken != want.PageToken || page.TotalRows != want.TotalRows || page.JobComplete != want.JobComplete {
		t.Errorf("page = %+v, want token %q total %d complete %v", page, want.PageToken, want.TotalRows, want.JobComplete)
	}

	if (page.Schema == nil) != (want.Schema == nil) {
		t.Fatalf("schema = %+v, want %+v", page.Schema, want.Schema)
	}

	if want.Schema == nil {
		return
	}

	wantRows, err := DecodeRows(want.Schema.Fields, want.Rows)
	if err != nil {
		t.Fatal(err)
	}

	got, err := DecodeRowsJSON(page.Schema.Fields, page.Rows)
	if err != nil || !sameRows(got, wantRows) {
		t.Errorf("rows = %#v, %v\nwant %#v", got, err, wantRows)
	}
}

func TestParseRawPage(t *testing.T) {
	var row bigquery.TableRow
	if err := json.Unmarshal([]byte(rowJSON), &row); err != nil {
		t.Fatal(err)
	}

	marshalled, err := json.Marshal(bigquery.GetQueryResultsResponse{
		JobComplete: true, Schema: &bigquery.TableSchema{Fields: nestedSchema()},
		Rows: []*bigquery.TableRow{&row}, TotalRows: 1 << 40, PageToken: "t",
	})
	if err != nil {
		t.Fatal(err)
	}

	bodies := map[string]string{
		"marshalled": string(marshalled),
		"hand":       pageBody,
		"no rows":    `{"jobComplete":true,"totalRows":"0","schema":{"fields":[{"name":"a","type":"STRING"}]}}`,
		"null rows":  `{"jobComplete":true,"rows":null,"schema":{"fields":[{"name":"a","type":"STRING"}]}}`,
		"incomplete": `{"jobComplete":false}`,
	}

	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			page, err := ParseRawPage([]byte(body))
			if err != nil {
				t.Fatal(err)
			}

			checkPageLikeGenerated(t, []byte(body), page)
		})
	}

	if _, err := ParseRawPage([]byte(`{"rows":[{"f":[}]}`)); err == nil {
		t.Error("malformed body parsed")
	}

	// Entries in errors do not mean the job failed: the page opens.
	warned := `{"jobComplete":true,"schema":{"fields":[{"name":"a","type":"STRING"}]},"rows":[{"f":[{"v":"x"}]}],` +
		`"errors":[{"reason":"invalid","message":"Cannot parse row 7; skipped"}]}`
	if page, err := ParseRawPage([]byte(warned)); err != nil || string(page.Rows) != `[{"f":[{"v":"x"}]}]` {
		t.Errorf("complete page with warnings: page = %+v, err = %v", page, err)
	}
}

func TestRawPageFromMatchesGenerated(t *testing.T) {
	var resp bigquery.GetQueryResultsResponse
	if err := json.Unmarshal([]byte(pageBody), &resp); err != nil {
		t.Fatal(err)
	}

	page, err := RawPageFrom(&resp)
	if err != nil {
		t.Fatal(err)
	}

	checkPageLikeGenerated(t, []byte(pageBody), page)

	empty, err := RawPageFrom(&bigquery.GetQueryResultsResponse{JobComplete: true})
	if err != nil || empty.Rows != nil {
		t.Errorf("empty page = %+v, %v", empty, err)
	}
}

func TestResultPageRawRequest(t *testing.T) {
	f := &fakeBQ{}
	c := newTestClient(t, f)

	page, err := c.ResultPageRaw(context.Background(), JobRef{Project: "p", JobID: "job_page", Location: "EU"}, "tok1", 500)
	if err != nil {
		t.Fatal(err)
	}

	checkPageLikeGenerated(t, []byte(pageBody), page)

	q := f.pageQuery.Load()
	if q == nil {
		t.Fatal("no request")
	}

	want := map[string]string{
		"location": "EU", "pageToken": "tok1", "maxResults": "500", "alt": "json", "prettyPrint": "false",
		"formatOptions.useInt64Timestamp": "true",
	}
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("%s = %q, want %q (query %v)", k, got, v, *q)
		}
	}

	if _, err := c.ResultPageRaw(context.Background(), JobRef{Project: "p", JobID: "job_page"}, "", 0); err != nil {
		t.Fatal(err)
	}

	if q := f.pageQuery.Load(); q.Get("maxResults") != "1000" || q.Has("location") {
		t.Errorf("defaults: query %v", *q)
	}

	if _, err := c.ResultPageRaw(context.Background(), JobRef{Project: "p", JobID: "missing"}, "", 0); !IsNotFound(err) {
		t.Errorf("IsNotFound(%v) = false", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.ResultPageRaw(ctx, JobRef{Project: "p", JobID: "job_page"}, "", 0); err == nil || ctx.Err() == nil {
		t.Errorf("cancelled: err = %v", err)
	}
}

// TestResultPageRawAuthenticates checks the raw client built from the
// production options (no injected HTTP client) sends the bearer token,
// as the generated client does.
func TestResultPageRawAuthenticates(t *testing.T) {
	auth := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth <- r.Header.Get("Authorization")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pageBody))
	}))
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok-raw", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/")},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.ResultPage(context.Background(), JobRef{Project: "p", JobID: "j"}, "", 0); err != nil {
		t.Fatal(err)
	}

	if got := <-auth; got != "Bearer tok-raw" {
		t.Errorf("generated client Authorization = %q", got)
	}

	if _, err := c.ResultPageRaw(context.Background(), JobRef{Project: "p", JobID: "j"}, "", 0); err != nil {
		t.Fatal(err)
	}

	if got := <-auth; got != "Bearer tok-raw" {
		t.Errorf("raw client Authorization = %q", got)
	}
}
