package bq

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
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
	if err == nil || !strings.Contains(err.Error(), "Syntax error yyy") || !strings.Contains(err.Error(), "invalidQuery") {
		t.Errorf("body under the bound not parsed: %.200v", err)
	}
}
