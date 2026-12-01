package bq

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/option"
)

// repeatReader yields pattern forever, without allocating its output.
type repeatReader struct {
	pattern []byte
	off     int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.pattern[r.off]
		r.off = (r.off + 1) % len(r.pattern)
	}

	return len(p), nil
}

// jsonBody streams a JSON object of exactly n bytes whose "rows" array
// holds most of them, so a reader must consume the whole body to finish
// the array.
func jsonBody(prefix string, n int64) io.Reader {
	const suffix = `1]}`

	fill := n - int64(len(prefix)) - int64(len(suffix))
	pairs, pad := fill/2, fill%2

	return io.MultiReader(strings.NewReader(prefix),
		io.LimitReader(&repeatReader{pattern: []byte("1,")}, 2*pairs),
		strings.NewReader(strings.Repeat(" ", int(pad))+suffix))
}

func TestBoundedReaderAtTheLimit(t *testing.T) {
	const limit = 1000

	for _, c := range []struct {
		n    int64
		fail bool
	}{{0, false}, {limit - 1, false}, {limit, false}, {limit + 1, true}, {3 * limit, true}} {
		got, err := io.ReadAll(newBoundedReader(io.LimitReader(&repeatReader{pattern: []byte("abc")}, c.n), limit))

		switch {
		case c.fail && !errors.Is(err, ErrResponseTooLarge):
			t.Errorf("%d bytes: %d read, %v; want ErrResponseTooLarge", c.n, len(got), err)
		case !c.fail && (err != nil || int64(len(got)) != c.n):
			t.Errorf("%d bytes: %d read, %v", c.n, len(got), err)
		}
	}
}

// bodyServer answers every request with a fresh body() stream.
func bodyServer(t *testing.T, body func() io.Reader) *Client {
	t.Helper()

	return bodyServerStatus(t, http.StatusOK, body)
}

// bodyServerStatus is bodyServer answering with status.
func bodyServerStatus(t *testing.T, status int, body func() io.Reader) *Client {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.Copy(w, body())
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

	return c
}

func checkTooLarge(t *testing.T, err error) {
	t.Helper()

	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("err = %v, want ErrResponseTooLarge", err)
	}

	if msg := err.Error(); !strings.Contains(msg, "128 MiB") || !strings.Contains(msg, "Export") {
		t.Errorf("the error does not name the limit and the way out: %q", msg)
	}

	if msg := err.Error(); strings.Count(msg, "bq: ") > 1 {
		t.Errorf("the error stutters: %q", msg)
	}
}

// TestRESTPageBodyCap reads result pages of exactly MaxResponseBytes and
// one byte more.
func TestRESTPageBodyCap(t *testing.T) {
	for _, n := range []int64{MaxResponseBytes, MaxResponseBytes + 1} {
		c := bodyServer(t, func() io.Reader { return jsonBody(`{"jobComplete":true,"rows":[`, n) })

		body, err := c.getQueryResultsBody(t.Context(), JobRef{Project: "p", JobID: "j"}, "", 10)
		if n > MaxResponseBytes {
			checkTooLarge(t, err)

			continue
		}

		if err != nil || int64(len(body)) != n {
			t.Fatalf("a body at the limit: %d bytes, %v", len(body), err)
		}
	}
}

// TestQueryBodyCap streams jobs.query answers of exactly MaxResponseBytes
// and one byte more, the inline rows taking almost all of it.
func TestQueryBodyCap(t *testing.T) {
	for _, n := range []int64{MaxResponseBytes, MaxResponseBytes + 1} {
		c := bodyServer(t, func() io.Reader {
			return jsonBody(`{"kind":"bigquery#queryResponse","jobComplete":true,"totalRows":"1","rows":[`, n)
		})

		res, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT 1"})
		if n > MaxResponseBytes {
			checkTooLarge(t, err)

			continue
		}

		if err != nil || len(res.RawRows) < MaxResponseBytes-200 {
			t.Fatalf("an answer at the limit: %d raw row bytes, %v", len(res.RawRows), err)
		}
	}
}
