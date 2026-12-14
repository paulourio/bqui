package bq

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"
)

// countingTransport counts the response body bytes the client reads.
type countingTransport struct{ read atomic.Int64 }

func (t *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		res.Body = &countingBody{ReadCloser: res.Body, n: &t.read}
	}

	return res, err
}

type countingBody struct {
	io.ReadCloser
	n *atomic.Int64
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n.Add(int64(n))

	return n, err
}

// errorClient is a client whose jobs.query answers status with body.
func errorClient(t *testing.T, status int, body string) (*Client, *countingTransport) {
	t.Helper()

	return handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
}

// handlerClient is a client of a test server running h.
func handlerClient(t *testing.T, h http.Handler) (*Client, *countingTransport) {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	tr := &countingTransport{}

	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/bigquery/v2/"),
			option.WithHTTPClient(&http.Client{Transport: tr}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c, tr
}

// An error body past maxErrorBodyBytes is read only up to the bound; one
// just under it is read and parsed in full.
func TestQueryErrorBodyBound(t *testing.T) {
	huge := strings.Repeat("x", 4*maxErrorBodyBytes)
	c, tr := errorClient(t, http.StatusBadRequest, huge)

	if _, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT 1"}); err == nil {
		t.Fatal("want an error")
	}

	if got := tr.read.Load(); got > maxErrorBodyBytes+64<<10 {
		t.Errorf("read %d bytes of a %d-byte error body; bound is %d", got, len(huge), maxErrorBodyBytes)
	}

	pad := strings.Repeat("y", maxErrorBodyBytes-200)
	under := `{"error":{"code":400,"message":"Syntax error ` + pad + `","errors":[{"reason":"invalidQuery","message":"m"}]}}`
	c, _ = errorClient(t, http.StatusBadRequest, under)

	_, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT 1"})

	var qe *QueryError
	if !errors.As(err, &qe) || qe.Reason != "invalidQuery" || !strings.HasPrefix(qe.Message, "Syntax error yyy") {
		t.Fatalf("body under the bound not parsed: %.200v", err)
	}

	if len(qe.Message) > maxErrorMessageBytes || !strings.HasSuffix(qe.Message, "…") {
		t.Errorf("message of %d bytes not cut to %d", len(qe.Message), maxErrorMessageBytes)
	}
}

// BigQuery's HTTP errors of jobs.query keep their status, reason and
// message, and match ErrQueryFailed.
func TestQueryHTTPErrors(t *testing.T) {
	cases := []struct {
		status      int
		reason, msg string
	}{
		{400, "invalidQuery", `Syntax error: Unexpected identifier \"SELEC\" at [2:7]`},
		{403, "accessDenied", "Access Denied: Table p:d.t: User does not have permission to query table p:d.t, or perhaps it does not exist."},
		{404, "notFound", "Not found: Table p:d.t was not found in location US"},
		{500, "backendError", "Backend error"},
		{401, "", "Request had invalid authentication credentials."},
	}

	for _, tc := range cases {
		body := `{"error":{"code":` + strconv.Itoa(tc.status) + `,"message":"` + tc.msg + `","errors":[{"reason":"` + tc.reason + `","message":"x"}],"status":"S"}}`
		c, _ := errorClient(t, tc.status, body)

		_, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT 1"})

		var qe *QueryError
		if !errors.As(err, &qe) || !errors.Is(err, ErrQueryFailed) {
			t.Fatalf("%d: err = %v (%T)", tc.status, err, err)
		}

		want := strings.ReplaceAll(tc.msg, `\"`, `"`)
		if qe.Status != tc.status || qe.Reason != tc.reason || qe.Message != want {
			t.Errorf("%d: got %+v", tc.status, qe)
		}
	}
}

// A job that fails while polled is reported as an HTTP error of
// jobs.getQueryResults: a QueryError too.
func TestGetQueryResultsJobError(t *testing.T) {
	c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"jobReference":{"projectId":"p","jobId":"j","location":"US"},"jobComplete":false}`)

			return
		}

		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":400,"message":"Unrecognized name: x at [1:8]","errors":[{"reason":"invalidQuery"}]}}`)
	}))

	_, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT x"})

	var qe *QueryError
	if !errors.As(err, &qe) || qe.Reason != "invalidQuery" || qe.Message != "Unrecognized name: x at [1:8]" {
		t.Fatalf("err = %v", err)
	}
}

// A finished job's error list and error result keep their reason, and no
// "(query)" location suffix is added to the message.
func TestJobErrorReason(t *testing.T) {
	c, _ := handlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jobComplete":true,"errors":[{"reason":"invalidQuery","location":"query","message":"Bad thing at [1:3]"},{"reason":"other","message":"Bad thing at [1:3]"},{"message":"Second"}]}`)
	}))

	_, err := c.Query(context.Background(), QueryRequest{SQL: "SELECT 1"})

	var qe *QueryError
	if !errors.As(err, &qe) || qe.Reason != "invalidQuery" || qe.Message != "Bad thing at [1:3]; Second" {
		t.Fatalf("err = %#v", err)
	}

	err = JobError(&bigquery.ErrorProto{Reason: "stopped", Location: "query", Message: "Job execution was cancelled"})
	if !errors.As(err, &qe) || qe.Reason != "stopped" || qe.Message != "Job execution was cancelled" || !errors.Is(err, ErrQueryFailed) {
		t.Errorf("JobError = %#v", err)
	}

	if JobError(nil) != nil {
		t.Error("JobError(nil) != nil")
	}
}

// An error list of null entries is no error; a null beside a real entry
// keeps the real entry's reason and message.
func TestQueryErrorFromProtosSkipsNull(t *testing.T) {
	if err := queryErrorFromProtos([]*bigquery.ErrorProto{nil}); err != nil {
		t.Fatalf("[nil] = %#v, want nil", err)
	}

	if err := queryErrorFromProtos([]*bigquery.ErrorProto{nil, nil}); err != nil {
		t.Fatalf("[nil, nil] = %#v, want nil", err)
	}

	err := queryErrorFromProtos([]*bigquery.ErrorProto{nil, {Reason: "x", Message: "m"}})

	var qe *QueryError
	if !errors.As(err, &qe) || qe.Reason != "x" || qe.Message != "m" {
		t.Fatalf("[nil, x] = %#v, want reason x, message m", err)
	}
}

// Transport failures stay wrapped as "bq: query:" errors, not QueryErrors.
func TestQueryTransportErrorIsNotQueryError(t *testing.T) {
	c, err := New(context.Background(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{option.WithEndpoint("http://127.0.0.1:1/bigquery/v2/")},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.Query(context.Background(), QueryRequest{SQL: "SELECT 1"})

	var qe *QueryError
	if err == nil || errors.As(err, &qe) || !strings.HasPrefix(err.Error(), "bq: query: ") {
		t.Errorf("err = %v", err)
	}
}

// A further result page fails, as a QueryError, only when BigQuery answers
// with an HTTP error, which is how a failed job's pages come back. Entries
// in a page's errors list do not mean the job failed (BigQuery's docs): a
// complete page with warnings opens with its rows, as the official client
// reads it.
func TestResultPageErrors(t *testing.T) {
	fetchers := map[string]func(*Client) error{
		"ResultPage": func(c *Client) error {
			_, err := c.ResultPage(t.Context(), JobRef{Project: "p", JobID: "j"}, "tok", 10)

			return err
		},
		"ResultPageRaw": func(c *Client) error {
			_, err := c.ResultPageRaw(t.Context(), JobRef{Project: "p", JobID: "j"}, "tok", 10)

			return err
		},
	}

	cases := []struct {
		name     string
		status   int
		body     string
		reason   string // "" = no error
		notFound bool
	}{
		{
			"failed job", 400,
			`{"error":{"code":400,"message":"Query exceeded resource limits",` +
				`"errors":[{"reason":"resourcesExceeded","message":"Query exceeded resource limits"}]}}`,
			"resourcesExceeded", false,
		},
		{
			"warnings in a complete page", 200,
			`{"jobComplete":true,"totalRows":"1","schema":{"fields":[{"name":"n","type":"INTEGER"}]},"rows":[{"f":[{"v":"1"}]}],` +
				`"errors":[{"reason":"invalid","message":"Cannot parse row 7; skipped"}]}`,
			"", false,
		},
		{
			"bad page token", 400,
			`{"error":{"code":400,"message":"Invalid pageToken","errors":[{"reason":"invalid","message":"Invalid pageToken"}]}}`,
			"invalid", false,
		},
		{
			"missing job", 404,
			`{"error":{"code":404,"message":"Not found: Job p:j","errors":[{"reason":"notFound","message":"Not found: Job p:j"}]}}`,
			"notFound", true,
		},
		{
			"rows", 200,
			`{"jobComplete":true,"totalRows":"1","schema":{"fields":[{"name":"n","type":"INTEGER"}]},"rows":[{"f":[{"v":"1"}]}]}`,
			"", false,
		},
		{
			"errors in an incomplete page", 200,
			`{"jobComplete":false,"errors":[{"reason":"backendError","message":"retrying"}]}`,
			"", false,
		},
	}

	for fname, fetch := range fetchers {
		for _, tc := range cases {
			t.Run(fname+"/"+tc.name, func(t *testing.T) {
				c, _ := errorClient(t, tc.status, tc.body)
				err := fetch(c)

				if tc.reason == "" {
					if err != nil {
						t.Fatalf("err = %v", err)
					}

					return
				}

				qe, ok := errors.AsType[*QueryError](err)
				if !ok || qe.Reason != tc.reason || !errors.Is(err, ErrQueryFailed) {
					t.Fatalf("err = %v (%T), want a QueryError with reason %q", err, err, tc.reason)
				}

				if tc.status != 200 && qe.Status != tc.status {
					t.Errorf("status = %d, want %d", qe.Status, tc.status)
				}

				if IsNotFound(err) != tc.notFound {
					t.Errorf("IsNotFound = %v, want %v", !tc.notFound, tc.notFound)
				}
			})
		}
	}
}
