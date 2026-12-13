package bq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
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

	_, raw, skipped, err := readQueryResponse(strings.NewReader(body), 1000, true, nil, func() { cutCalled = true })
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

// A query stopped before its request went out created no job: nothing is
// sent.
func TestQueryCancelledBeforeSendAsksNothing(t *testing.T) {
	var posts atomic.Int32

	c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		posts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jobReference":{"projectId":"p","jobId":"j"},"jobComplete":false}`)
	}))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	called := false

	_, err := c.Query(ctx, QueryRequest{
		SQL: "SELECT n", OnJob: func(JobRef) { called = true },
		OnDetached: func(<-chan struct{}) { called = true },
	})
	if !errors.Is(err, context.Canceled) || called || posts.Load() != 0 {
		t.Fatalf("err = %v, OnJob called = %v, requests = %d", err, called, posts.Load())
	}
}

func withAbandonedQueryWait(t *testing.T, d time.Duration) {
	t.Helper()

	old := abandonedQueryWait
	abandonedQueryWait = d

	t.Cleanup(func() { abandonedQueryWait = old })
}

// waitNoAbandonedQuery fails unless every goroutine startQuery started has
// ended within d.
func waitNoAbandonedQuery(t *testing.T, d time.Duration) {
	t.Helper()

	deadline := time.Now().Add(d)

	for {
		buf := make([]byte, 1<<20)
		if !strings.Contains(string(buf[:runtime.Stack(buf, true)]), "(*Client).startQuery") {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("a startQuery goroutine outlived its bound by %v", d)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// Stop while jobs.query still waits (up to firstWait) returns at once, but
// the request goes on: BigQuery names the job in its answer, OnJob gets it
// after Query returned, and the rows after the job reference are not read.
// The query is sent once (read-only queries may ignore requestId).
func TestQueryStoppedDuringFirstWaitReportsJob(t *testing.T) {
	var posts atomic.Int32

	arrived, release, cut := make(chan struct{}), make(chan struct{}), make(chan struct{})

	c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // so the server notices the client going away
		posts.Add(1)
		close(arrived)
		<-release

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"schema":{"fields":[{"name":"n","type":"INTEGER"}]},`+
			`"jobReference":{"projectId":"p","jobId":"job-1","location":"US"},"totalRows":"3","rows":[{"f":[{"v":"1"}]}`)
		w.(http.Flusher).Flush()

		select {
		case <-r.Context().Done():
			close(cut)
		case <-time.After(5 * time.Second):
		}
	}))

	ctx, cancel := context.WithCancel(t.Context())
	jobs := make(chan JobRef, 2)

	go func() {
		<-arrived
		cancel()
	}()

	_, err := c.Query(ctx, QueryRequest{SQL: "SELECT n", OnJob: func(j JobRef) { jobs <- j }})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	select {
	case j := <-jobs:
		t.Fatalf("OnJob(%v) before BigQuery answered", j)
	default:
	}

	close(release)

	select {
	case j := <-jobs:
		if j.JobID != "job-1" {
			t.Fatalf("OnJob(%v), want job-1", j)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnJob never got the job of the stopped query")
	}

	select {
	case <-cut:
	case <-time.After(5 * time.Second):
		t.Fatal("the rows after the job reference were read")
	}

	if n := posts.Load(); n != 1 {
		t.Fatalf("jobs.query sent %d times, want once", n)
	}

	waitNoAbandonedQuery(t, 2*time.Second)
}

// Stop while jobs.query waits reports the request going on (OnDetached),
// once and before Query returns; its done channel closes only after OnJob
// got the job. A query without OnJob keeps no request, so it reports none.
func TestQueryStoppedReportsDetachedRequest(t *testing.T) {
	withAbandonedQueryWait(t, 5*time.Second)

	for _, wantJob := range []bool{true, false} {
		t.Run(fmt.Sprintf("OnJob=%v", wantJob), func(t *testing.T) {
			arrived, release := make(chan struct{}), make(chan struct{})

			c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				close(arrived)
				<-release

				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"jobReference":{"projectId":"p","jobId":"job-1","location":"US"},"jobComplete":false}`)
			}))

			ctx, cancel := context.WithCancel(t.Context())

			go func() {
				<-arrived
				time.Sleep(100 * time.Millisecond)
				cancel()
			}()

			var (
				mu       sync.Mutex
				detached []<-chan struct{}
				jobAt    int // when OnJob ran: 0 done open, 1 done closed, 2 not reported; -1 before
			)

			jobAt = -1
			req := QueryRequest{SQL: "SELECT n", OnDetached: func(done <-chan struct{}) {
				mu.Lock()
				detached = append(detached, done)
				mu.Unlock()
			}}

			jobs := make(chan JobRef, 1)
			if wantJob {
				req.OnJob = func(j JobRef) {
					mu.Lock()
					switch {
					case len(detached) == 0:
						jobAt = 2 // never reported
					case isClosed(detached[0]):
						jobAt = 1 // done closed before OnJob
					default:
						jobAt = 0
					}
					mu.Unlock()
					jobs <- j
				}
			}

			if _, err := c.Query(ctx, req); !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}

			mu.Lock()
			n := len(detached)
			mu.Unlock()

			close(release)

			if !wantJob {
				if n != 0 {
					t.Fatalf("OnDetached called %d times without OnJob, want none", n)
				}

				return
			}

			if n != 1 {
				t.Fatalf("OnDetached called %d times before Query returned, want once", n)
			}

			select {
			case <-detached[0]:
			case <-time.After(5 * time.Second):
				t.Fatal("the detached request's done never closed")
			}

			select {
			case j := <-jobs:
				if j.JobID != "job-1" {
					t.Fatalf("OnJob(%v), want job-1", j)
				}
			default:
				t.Fatal("done closed before OnJob got the job")
			}

			mu.Lock()
			defer mu.Unlock()

			if jobAt != 0 || len(detached) != 1 {
				t.Fatalf("done closed before OnJob ran (%d), OnDetached calls %d", jobAt, len(detached))
			}

			waitNoAbandonedQuery(t, 2*time.Second)
		})
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// A stopped query's request is kept abandonedQueryWait at most: an answer
// just under the bound still names the job; one past it is never read,
// and the request's goroutine ends at the bound.
func TestQueryStoppedRequestBound(t *testing.T) {
	const bound = 400 * time.Millisecond

	cases := []struct {
		name  string
		delay time.Duration
		job   bool
	}{
		{"under", bound / 4, true},
		{"over", 3 * bound, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withAbandonedQueryWait(t, bound)

			arrived, gone := make(chan struct{}), make(chan struct{})

			c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body) // so the server notices the client going away
				close(arrived)

				select {
				case <-r.Context().Done():
					close(gone)

					return
				case <-time.After(tc.delay):
				}

				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"jobReference":{"projectId":"p","jobId":"j"},"jobComplete":false}`)
			}))

			ctx, cancel := context.WithCancel(t.Context())
			jobs := make(chan JobRef, 1)

			go func() {
				<-arrived
				cancel()
			}()

			start := time.Now()

			if _, err := c.Query(ctx, QueryRequest{SQL: "SELECT n", OnJob: func(j JobRef) { jobs <- j }}); !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v", err)
			}

			if d := time.Since(start); d > bound/2 {
				t.Fatalf("Query took %v to return after Stop", d)
			}

			if tc.job {
				select {
				case <-jobs:
				case <-time.After(5 * time.Second):
					t.Fatal("OnJob not called for an answer under the bound")
				}
			} else {
				select {
				case <-gone:
				case <-time.After(5 * time.Second):
					t.Fatal("the request outlived its bound")
				}
			}

			waitNoAbandonedQuery(t, bound)

			select {
			case j := <-jobs:
				if !tc.job {
					t.Fatalf("OnJob(%v) for an answer past the bound", j)
				}
			default:
			}
		})
	}
}

// The bound starts at Stop: a query nobody stopped waits for its answer
// however long past abandonedQueryWait it comes.
func TestQueryNotStoppedOutlivesAbandonedBound(t *testing.T) {
	withAbandonedQueryWait(t, 50*time.Millisecond)

	c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jobComplete":true,"totalRows":"0","schema":{"fields":[{"name":"n","type":"INTEGER"}]}}`)
	}))

	if _, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT n"}); err != nil {
		t.Fatal(err)
	}
}

// Stop while an answer's rows are streaming stops reading them: only the
// job named before the rows was still wanted.
func TestQueryStoppedDuringRowsStopsReading(t *testing.T) {
	withAbandonedQueryWait(t, 5*time.Second)

	started, gone := make(chan struct{}), make(chan struct{})

	c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // so the server notices the client going away
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"schema":{"fields":[{"name":"n","type":"INTEGER"}]},`+
			`"jobReference":{"projectId":"p","jobId":"j"},"totalRows":"3","jobComplete":true,"rows":[{"f":[{"v":"1"}]}`)
		w.(http.Flusher).Flush()
		close(started)

		for range 400 { // a slow rows stream, 4 s
			select {
			case <-r.Context().Done():
				close(gone)

				return
			case <-time.After(10 * time.Millisecond):
			}

			_, _ = io.WriteString(w, `,{"f":[{"v":"2"}]}`)
			w.(http.Flusher).Flush()
		}

		_, _ = io.WriteString(w, `]}`)
	}))

	ctx, cancel := context.WithCancel(t.Context())

	go func() {
		<-started
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	jobs := make(chan JobRef, 1)

	if _, err := c.Query(ctx, QueryRequest{SQL: "SELECT n", OnJob: func(j JobRef) { jobs <- j }}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}

	select {
	case <-gone:
	case <-time.After(time.Second):
		t.Fatal("rows still read a second after Stop")
	}

	select {
	case j := <-jobs:
		if j.JobID != "j" {
			t.Fatalf("OnJob(%v), want j", j)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnJob never got the job named before the rows")
	}

	waitNoAbandonedQuery(t, time.Second)
}
