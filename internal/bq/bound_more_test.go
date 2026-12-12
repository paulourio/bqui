package bq

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
)

// spacedBody streams a JSON object of exactly n bytes, mostly whitespace
// between its fields: cheap to decode, whatever the size.
func spacedBody(head, tail string, n int64) io.Reader {
	fill := n - int64(len(head)) - int64(len(tail))

	return io.MultiReader(strings.NewReader(head),
		io.LimitReader(&repeatReader{pattern: []byte(" ")}, fill), strings.NewReader(tail))
}

// TestPollBodyCap long-polls a job whose answer is exactly
// MaxResponseBytes, and one byte more, through the generated client: the
// transport bounds every body, not only the raw ones.
func TestPollBodyCap(t *testing.T) {
	for _, n := range []int64{MaxResponseBytes, MaxResponseBytes + 1} {
		c := bodyServer(t, func() io.Reader {
			return spacedBody(`{"jobComplete":true,`, `"totalRows":"0"}`, n)
		})

		qr, err := c.pollResults(t.Context(), JobRef{Project: "p", JobID: "j"}, 0)
		if n > MaxResponseBytes {
			checkTooLarge(t, err)

			continue
		}

		if err != nil || !qr.JobComplete {
			t.Fatalf("a poll at the limit: %+v, %v", qr, err)
		}
	}
}

// TestErrorBodyCut checks that error bodies stay cut at maxErrorBodyBytes
// under the transport.
func TestErrorBodyCut(t *testing.T) {
	c := bodyServerStatus(t, http.StatusInternalServerError, func() io.Reader {
		return io.LimitReader(&repeatReader{pattern: []byte("x")}, 2*maxErrorBodyBytes)
	})

	_, err := c.getQueryResultsBody(t.Context(), JobRef{Project: "p", JobID: "j"}, "", 10)

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) {
		t.Fatalf("err is %T, want a *googleapi.Error", err)
	}

	if len(gerr.Body) != maxErrorBodyBytes {
		t.Fatalf("error body of %d bytes, want %d", len(gerr.Body), maxErrorBodyBytes)
	}
}

// TestJobAnswerOverCapSkipsRows reads jobs.query answers with SkipJobRows,
// as the app does when Storage is on: a job's answer past the cap leaves
// its rows to the destination table, whether the rows or a field after
// them cross the cap; a jobless answer, whose rows exist nowhere else,
// fails with the named limit.
func TestJobAnswerOverCapSkipsRows(t *testing.T) {
	const limit = 1000

	job := `{"jobReference":{"projectId":"p","jobId":"j"},"totalRows":"1","jobComplete":true,` +
		`"schema":{"fields":[{"name":"a","type":"STRING"}]},"rows":[`
	jobless := `{"totalRows":"1","jobComplete":true,"rows":[`
	afterRows := func(n int64) io.Reader {
		return spacedBody(job+`"x"],`, `"statementType":"SELECT"}`, n)
	}

	read := func(body io.Reader, skipJobRows bool) (*readResult, bool) {
		cut := false
		resp, raw, skipped, err := readQueryResponse(newBoundedReader(body, limit), 10, skipJobRows, nil,
			func() { cut = true })

		return &readResult{resp != nil, raw, skipped, err}, cut
	}

	for _, c := range []struct {
		name string
		body func(n int64) io.Reader
		skip bool
	}{
		{"rows cross", func(n int64) io.Reader { return jsonBody(job, n) }, true},
		{"a field after the rows crosses", afterRows, true},
	} {
		if r, _ := read(c.body(limit), c.skip); r.err != nil || r.skipped || r.raw == nil {
			t.Errorf("%s, at the limit: %+v", c.name, r)
		}

		if r, cut := read(c.body(limit+1), c.skip); r.err != nil || !r.skipped || r.raw != nil || !cut || !r.resp {
			t.Errorf("%s, one byte over: %+v, cut %v; want the rows skipped", c.name, r, cut)
		}
	}

	if r, _ := read(jsonBody(job, limit+1), false); !errors.Is(r.err, ErrResponseTooLarge) {
		t.Errorf("a job answer without SkipJobRows: %+v, want ErrResponseTooLarge", r)
	}

	if r, _ := read(jsonBody(jobless, limit+1), true); !errors.Is(r.err, ErrResponseTooLarge) {
		t.Errorf("a jobless answer: %+v, want ErrResponseTooLarge", r)
	} else if msg := r.err.Error(); strings.Contains(msg, "query response") {
		t.Errorf("the error stutters: %q", msg)
	}
}

type readResult struct {
	resp    bool
	raw     []byte
	skipped bool
	err     error
}
