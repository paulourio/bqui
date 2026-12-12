package bq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"
)

// streamBQ serves jobs.query bodies the way BigQuery does: schema,
// jobReference and totalRows first, then the rows, sent slowly (BigQuery
// streams rows at ~0.3 MB/s: a 10 MB row takes ~36 s), then metadata.
type streamBQ struct {
	job        bool          // the response names a job
	schemaCols int           // schema fields when > 0 (default 1)
	total      int           // totalRows
	rows       int           // rows in the body
	rowDelay   time.Duration // pause before each row
	polls      atomic.Int32  // getQueryResults calls
	pollMax    atomic.Value  // maxResults of the last poll
	pending    bool          // the query response is incomplete (no rows)
}

func (f *streamBQ) schemaJSON() string {
	if f.schemaCols <= 1 {
		return `{"fields":[{"name":"n","type":"INTEGER"}]}`
	}

	var b strings.Builder

	b.WriteString(`{"fields":[`)

	for i := range f.schemaCols {
		if i > 0 {
			b.WriteByte(',')
		}

		_, _ = fmt.Fprintf(&b, `{"name":"column_with_long_name_%04d","type":"INTEGER"}`, i)
	}

	b.WriteString(`]}`)

	return b.String()
}

func (f *streamBQ) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2")
	flush := func() {
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}

	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodPost && path == "/projects/p/queries":
		ref := ""
		if f.job {
			ref = `"jobReference":{"projectId":"p","jobId":"job_s","location":"US"},`
		}

		if f.pending {
			_, _ = fmt.Fprintf(w, `{"kind":"bigquery#queryResponse",%s"jobComplete":false}`, ref)

			return
		}

		_, _ = fmt.Fprintf(w, `{"kind":"bigquery#queryResponse","schema":%s,%s"totalRows":"%d","rows":[`, f.schemaJSON(), ref, f.total)
		flush()

		for i := range f.rows {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(f.rowDelay):
			}

			if i > 0 {
				_, _ = w.Write([]byte(","))
			}

			_, _ = fmt.Fprintf(w, `{"f":[{"v":"%d"}]}`, i)
			flush()
		}

		_, _ = w.Write([]byte(`],"totalBytesProcessed":"5","jobComplete":true,"cacheHit":true,"queryId":"q_s","statementType":"SELECT"}`))
	case r.Method == http.MethodGet && path == "/projects/p/queries/job_s":
		f.polls.Add(1)
		f.pollMax.Store(r.URL.Query().Get("maxResults"))

		_, _ = fmt.Fprintf(w, `{"jobComplete":true,"schema":{"fields":[{"name":"n","type":"INTEGER"}]},"totalRows":"%d","jobReference":{"projectId":"p","jobId":"job_s","location":"US"}}`, f.total)
	case r.Method == http.MethodGet && path == "/projects/p/jobs/job_s":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jobReference":      map[string]any{"projectId": "p", "jobId": "job_s", "location": "US"},
			"status":            map[string]any{"state": "DONE"},
			"jobCreationReason": map[string]any{"code": "LARGE_RESULTS"},
			"configuration": map[string]any{"query": map[string]any{
				"destinationTable": map[string]any{"projectId": "p", "datasetId": "_anon", "tableId": "anon_s"},
			}},
			"statistics": map[string]any{"query": map[string]any{"statementType": "SELECT", "totalBytesProcessed": "5", "cacheHit": true}},
		})
	default:
		http.Error(w, `{"error":{"code":404,"message":"not found"}}`, http.StatusNotFound)
	}
}

func newStreamClient(t *testing.T, f *streamBQ) *Client {
	t.Helper()

	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/")},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// firstPage decodes the result's raw first page, checking it against the
// generic decode of the same JSON (encoding/json, then DecodeRows).
func firstPage(t *testing.T, res *QueryResult) [][]any {
	t.Helper()

	got, err := DecodeRowsJSON(res.Schema.Fields, res.RawRows)
	if err != nil {
		t.Fatal(err)
	}

	if res.RawRows == nil {
		return got
	}

	var generic []*bigquery.TableRow
	if err = json.Unmarshal(res.RawRows, &generic); err != nil {
		t.Fatal(err)
	}

	want, err := DecodeRows(res.Schema.Fields, generic)
	if err != nil || !sameRows(got, want) {
		t.Fatalf("raw first page %#v, generic %#v (%v)", got, want, err)
	}

	return got
}

func withInlineRowsWait(t *testing.T, d time.Duration) {
	t.Helper()

	old := inlineRowsWait
	inlineRowsWait = d

	t.Cleanup(func() { inlineRowsWait = old })
}

// A job whose rows trickle in past the wait is cut: the rows are left for
// the Storage Read API, the job's metadata comes from jobs.get.
func TestQuerySkipsSlowJobRows(t *testing.T) {
	withInlineRowsWait(t, 50*time.Millisecond)

	f := &streamBQ{job: true, total: 1, rows: 1, rowDelay: 10 * time.Second}
	c := newStreamClient(t, f)

	start := time.Now()

	res, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT n", SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Query waited %v for rows it skips", d)
	}

	if !res.RowsSkipped || res.RawRows != nil || len(firstPage(t, res)) != 0 || res.TotalRows != 1 {
		t.Fatalf("skipped = %v, rows = %d, total = %d", res.RowsSkipped, len(firstPage(t, res)), res.TotalRows)
	}

	if res.Destination == nil || res.Destination.Table != "anon_s" || res.Statement != "SELECT" ||
		res.BytesProc != 5 || !res.CacheHit || res.CreationReason != "LARGE_RESULTS" {
		t.Fatalf("metadata after the cut = %+v", res)
	}
}

// More rows than the first page can hold: the Runner reads them all from
// the destination anyway, so none are read here, however fast they come.
func TestQuerySkipsPartialJobPage(t *testing.T) {
	withInlineRowsWait(t, time.Hour)

	f := &streamBQ{job: true, total: 5000, rows: 1000, rowDelay: 10 * time.Second}
	c := newStreamClient(t, f)

	start := time.Now()

	res, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT n", SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	if d := time.Since(start); d > 5*time.Second || !res.RowsSkipped || len(firstPage(t, res)) != 0 {
		t.Fatalf("after %v: skipped = %v, rows = %d", d, res.RowsSkipped, len(firstPage(t, res)))
	}
}

// Rows that arrive within the wait are kept: small job results stay inline
// (Storage would add ~0.7 s).
func TestQueryKeepsFastJobRows(t *testing.T) {
	withInlineRowsWait(t, 5*time.Second)

	f := &streamBQ{job: true, total: 3, rows: 3}
	c := newStreamClient(t, f)

	res, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT n", SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	if res.RowsSkipped || len(firstPage(t, res)) != 3 || res.QueryID != "q_s" || res.BytesProc != 5 {
		t.Fatalf("skipped = %v, rows = %d, result = %+v", res.RowsSkipped, len(firstPage(t, res)), res)
	}
}

// Jobless answers carry the only copy of their rows: never cut, however
// slow (BigQuery bounds them at ~2 MB).
func TestQueryReadsJoblessRows(t *testing.T) {
	withInlineRowsWait(t, time.Millisecond)

	f := &streamBQ{total: 3, rows: 3, rowDelay: 20 * time.Millisecond}
	c := newStreamClient(t, f)

	res, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT n", SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	if res.Job != nil || res.RowsSkipped || len(firstPage(t, res)) != 3 {
		t.Fatalf("job = %v, skipped = %v, rows = %d", res.Job, res.RowsSkipped, len(firstPage(t, res)))
	}
}

// Without SkipJobRows every row is read, as before.
func TestQueryReadsJobRowsByDefault(t *testing.T) {
	withInlineRowsWait(t, time.Millisecond)

	f := &streamBQ{job: true, total: 2, rows: 2, rowDelay: 20 * time.Millisecond}
	c := newStreamClient(t, f)

	res, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT n"})
	if err != nil {
		t.Fatal(err)
	}

	if res.RowsSkipped || len(firstPage(t, res)) != 2 {
		t.Fatalf("skipped = %v, rows = %d", res.RowsSkipped, len(firstPage(t, res)))
	}
}

// A query still running after jobs.query's wait is polled for completion
// without rows (maxResults=0) when they are read elsewhere.
func TestQueryPollsWithoutRows(t *testing.T) {
	f := &streamBQ{job: true, total: 7, pending: true}
	c := newStreamClient(t, f)

	res, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT n", SkipJobRows: true})
	if err != nil {
		t.Fatal(err)
	}

	if f.polls.Load() == 0 || f.pollMax.Load() != "0" {
		t.Fatalf("polls = %d, maxResults = %v", f.polls.Load(), f.pollMax.Load())
	}

	if !res.RowsSkipped || res.TotalRows != 7 {
		t.Fatalf("skipped = %v, total = %d", res.RowsSkipped, res.TotalRows)
	}
}

// A jobless DML answer keeps its dmlStats: no job statistics follow.
func TestQueryKeepsDMLStats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"bigquery#queryResponse","jobComplete":true,"statementType":"INSERT",` +
			`"numDmlAffectedRows":"1204","dmlStats":{"insertedRowCount":"1204"}}`))
	}))
	t.Cleanup(srv.Close)

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint(srv.URL + "/bigquery/v2/")},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := c.Query(context.Background(), QueryRequest{SQL: "INSERT t VALUES (1)"})
	if err != nil {
		t.Fatal(err)
	}

	if res.Job != nil || res.DML == nil || res.DML.InsertedRowCount != 1204 || res.DMLAffected != 1204 {
		t.Fatalf("job = %v, dml = %+v, affected = %d", res.Job, res.DML, res.DMLAffected)
	}
}

// TestReadQueryResponseCutsWhenTotalExceedsMaxRows verifies that skipping
// inline rows because totalRows > maxRows cancels the HTTP request via cut().
func TestReadQueryResponseCutsWhenTotalExceedsMaxRows(t *testing.T) {
	body := `{"jobReference":{"projectId":"p","jobId":"j"},"totalRows":"5000","rows":[{"f":[{"v":"1"}]}]}`
	cutCalled := false

	_, raw, skipped, err := readQueryResponse(strings.NewReader(body), 1000, true, func() { cutCalled = true })
	if err != nil || !skipped || raw != nil || !cutCalled {
		t.Fatalf("skipped=%v raw=%v cut=%v err=%v; want skipped=true cut=true", skipped, raw, cutCalled, err)
	}
}

// TestQueryLargeSchemaCutsWithoutWaitingOnRows verifies that a >64 KiB schema
// (which grows json.Decoder's internal read buffer >= 64 KiB) does not cause
// greedyReader to block waiting for stalled "rows" before totalRows > maxRows
// or inlineRowsWait can cut the request.
func TestQueryLargeSchemaCutsWithoutWaitingOnRows(t *testing.T) {
	const cols = 2000 // > 100 KiB JSON schema

	t.Run("partial_page_total_exceeds_max", func(t *testing.T) {
		withInlineRowsWait(t, time.Hour)

		f := &streamBQ{job: true, schemaCols: cols, total: 5000, rows: 1000, rowDelay: 10 * time.Second}
		c := newStreamClient(t, f)

		start := time.Now()

		res, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT *", SkipJobRows: true})
		if err != nil {
			t.Fatal(err)
		}

		if d := time.Since(start); d > 2*time.Second || !res.RowsSkipped || res.RawRows != nil {
			t.Fatalf("after %v: skipped=%v rawRows=%d; want immediate cut", d, res.RowsSkipped, len(res.RawRows))
		}

		if len(res.Schema.Fields) != cols {
			t.Fatalf("schema fields = %d, want %d", len(res.Schema.Fields), cols)
		}
	})

	t.Run("slow_rows_inline_wait", func(t *testing.T) {
		withInlineRowsWait(t, 50*time.Millisecond)

		f := &streamBQ{job: true, schemaCols: cols, total: 1, rows: 1, rowDelay: 10 * time.Second}
		c := newStreamClient(t, f)

		start := time.Now()

		res, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT *", SkipJobRows: true})
		if err != nil {
			t.Fatal(err)
		}

		if d := time.Since(start); d > 2*time.Second || !res.RowsSkipped || res.RawRows != nil {
			t.Fatalf("after %v: skipped=%v rawRows=%d; want inlineRowsWait cut", d, res.RowsSkipped, len(res.RawRows))
		}

		if len(res.Schema.Fields) != cols {
			t.Fatalf("schema fields = %d, want %d", len(res.Schema.Fields), cols)
		}
	})
}

// A jobReference that names no job (null, or without a jobId) is a
// jobless answer: its rows are the only copy and are kept even when
// totalRows is past the first page. An absent reference is the control.
func TestQueryJoblessReferenceKeepsRows(t *testing.T) {
	refs := map[string]string{
		"absent": ``,
		"null":   `"jobReference":null,`,
		"empty":  `"jobReference":{"projectId":"p","jobId":""},`,
	}

	for name, ref := range refs {
		t.Run(name, func(t *testing.T) {
			c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"schema":{"fields":[{"name":"n","type":"INTEGER"}]},%s"totalRows":"15000",`+
					`"rows":[{"f":[{"v":"1"}]},{"f":[{"v":"2"}]}],"jobComplete":true}`, ref)
			}))

			res, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT n", SkipJobRows: true})
			if err != nil {
				t.Fatal(err)
			}

			if res.Job != nil || res.RowsSkipped || len(firstPage(t, res)) != 2 {
				t.Fatalf("job = %v, skipped = %v, rows = %d", res.Job, res.RowsSkipped, len(firstPage(t, res)))
			}
		})
	}
}

// Skipped rows end the read, so a schema sent after them is lost: Query
// polls once without rows to get it back. With the schema first (the
// control) it does not poll.
func TestQuerySkippedRowsKeepSchema(t *testing.T) {
	const (
		ref    = `"jobReference":{"projectId":"p","jobId":"j","location":"US"}`
		schema = `"schema":{"fields":[{"name":"n","type":"INTEGER"}]}`
		rows   = `"rows":[{"f":[{"v":"1"}]}]`
	)

	cases := []struct {
		name  string
		body  string
		polls int32
	}{
		{"schema first", `{` + schema + `,` + ref + `,"totalRows":"5000",` + rows + `,"jobComplete":true}`, 0},
		{"rows first", `{` + ref + `,"totalRows":"5000",` + rows + `,` + schema + `,"jobComplete":true}`, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				polls   atomic.Int32
				pollMax atomic.Value
			)

			c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")

				switch path := strings.TrimPrefix(r.URL.Path, "/bigquery/v2"); {
				case r.Method == http.MethodPost && path == "/projects/p/queries":
					_, _ = io.WriteString(w, tc.body)
				case r.Method == http.MethodGet && path == "/projects/p/queries/j":
					polls.Add(1)
					pollMax.Store(r.URL.Query().Get("maxResults"))
					_, _ = io.WriteString(w, `{`+schema+`,`+ref+`,"totalRows":"5000","jobComplete":true}`)
				case r.Method == http.MethodGet && path == "/projects/p/jobs/j":
					_, _ = io.WriteString(w, `{`+ref+`,"status":{"state":"DONE"},"configuration":{"query":{`+
						`"destinationTable":{"projectId":"p","datasetId":"_anon","tableId":"anon_j"}}},`+
						`"statistics":{"query":{"statementType":"SELECT"}}}`)
				default:
					http.Error(w, `{"error":{"code":404,"message":"not found"}}`, http.StatusNotFound)
				}
			}))

			res, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT n", SkipJobRows: true})
			if err != nil {
				t.Fatal(err)
			}

			if res.Schema == nil || !res.RowsSkipped || res.Destination == nil || res.TotalRows != 5000 {
				t.Fatalf("schema = %v, skipped = %v, destination = %v, total = %d",
					res.Schema, res.RowsSkipped, res.Destination, res.TotalRows)
			}

			if got := polls.Load(); got != tc.polls || got > 0 && pollMax.Load() != "0" {
				t.Fatalf("polls = %d (maxResults %v), want %d without rows", got, pollMax.Load(), tc.polls)
			}
		})
	}
}
