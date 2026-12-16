package bq

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"
)

type jobWarningTransport struct {
	polled, warn, fail bool
	checks             int
}

func (h *jobWarningTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"jobReference":{"projectId":"example","jobId":"example"},"jobComplete":true,"schema":{"fields":[{"name":"value","type":"INTEGER"}]},"totalRows":"1","rows":[{"f":[{"v":"1"}]}]}`
	if h.warn {
		body = strings.TrimSuffix(body, "}") + `,"errors":[{"reason":"warning","message":"synthetic warning"}]}`
	}
	switch {
	case strings.Contains(r.URL.Path, "/jobs/"):
		h.checks++
		body = `{"status":{"state":"DONE"}}`
		if h.fail {
			body = `{"status":{"state":"DONE","errorResult":{"reason":"invalidQuery","message":"control failure"}}}`
		}
	case h.polled && r.Method == http.MethodPost:
		body = `{"jobReference":{"projectId":"example","jobId":"example"},"jobComplete":false}`
	}
	return &http.Response{Status: "200 OK", StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestCompletedJobWarnings(t *testing.T) {
	for _, mode := range []string{"success", "failed job", "inline warning", "poll warning"} {
		t.Run(mode, func(t *testing.T) {
			h := &jobWarningTransport{polled: mode == "poll warning", warn: strings.Contains(mode, "warning"), fail: mode == "failed job"}
			c, err := New(t.Context(), Options{Project: "example", TokenProvider: func(context.Context) (string, error) { return "test", nil }, ClientOptions: []option.ClientOption{option.WithHTTPClient(&http.Client{Transport: h})}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := c.Query(t.Context(), QueryRequest{SQL: "SELECT 1"})
			if h.fail {
				if err == nil {
					t.Fatal("expected failure")
				}
				return
			}
			if err != nil || result == nil || result.TotalRows != 1 || h.checks != 1 || h.warn != (len(result.Warnings) > 0) {
				t.Errorf("jobs.get calls=%d err=%v", h.checks, err)
			}
		})
	}
}

type skipRowsWarningTransport struct {
	jobsGetCalls int
}

func (h *skipRowsWarningTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body string
	if strings.Contains(r.URL.Path, "/jobs/") {
		h.jobsGetCalls++
		body = `{"status":{"state":"DONE","errors":[{"reason":"warning","message":"synthetic skipped-rows warning"}]},"configuration":{"query":{"destinationTable":{"projectId":"example","datasetId":"_anon","tableId":"t1"}}}}`
	} else {
		body = `{"jobReference":{"projectId":"example","jobId":"j1"},"schema":{"fields":[{"name":"v","type":"INTEGER"}]},"totalRows":"2","rows":[{"f":[{"v":"1"}]},{"f":[{"v":"2"}]}],"errors":[{"reason":"warning","message":"synthetic skipped-rows warning"}],"jobComplete":true}`
	}

	return &http.Response{
		Status:     "200 OK",
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func TestSkippedJobRowsPreservesWarnings(t *testing.T) {
	h := &skipRowsWarningTransport{}
	c, err := New(t.Context(), Options{
		Project:       "example",
		TokenProvider: func(context.Context) (string, error) { return "test", nil },
		ClientOptions: []option.ClientOption{option.WithHTTPClient(&http.Client{Transport: h})},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := c.Query(t.Context(), QueryRequest{
		SQL:           "SELECT 1 UNION ALL SELECT 2",
		SkipJobRows:   true,
		MaxInlineRows: 1,
	})
	if err != nil {
		t.Fatalf("unexpected query error: %v", err)
	}

	if !res.RowsSkipped || h.jobsGetCalls != 1 {
		t.Fatalf("RowsSkipped=%v jobsGetCalls=%d, want true and 1", res.RowsSkipped, h.jobsGetCalls)
	}

	want := []string{"synthetic skipped-rows warning"}
	if got := WarningMessages(res.Warnings); !reflect.DeepEqual(got, want) {
		t.Errorf("WarningMessages(res.Warnings) = %v, want %v", got, want)
	}
}

func TestReadQueryResponseRejectsTrailingGarbage(t *testing.T) {
	for _, body := range []string{
		`{"jobComplete":true}<<<trailing-garbage>>>`,
		`{"jobComplete":true}{"extra":true}`,
		`{"jobComplete":true}123`,
	} {
		if _, _, _, err := readQueryResponse(strings.NewReader(body), 10, false, nil, func() {}); err == nil {
			t.Errorf("readQueryResponse(%q) accepted trailing data", body)
		}
	}

	// Trailing whitespace alone remains valid.
	if _, _, _, err := readQueryResponse(strings.NewReader("{\"jobComplete\":true} \t\n"), 10, false, nil, func() {}); err != nil {
		t.Errorf("trailing whitespace rejected: %v", err)
	}
}

func TestResponseStructure(t *testing.T) {
	if _, _, _, err := readQueryResponse(strings.NewReader(`{"jobComplete":true]`), 10, false, nil, func() {}); err == nil {
		t.Fatal("mismatched delimiter accepted")
	}
	for _, raw := range []string{`{"schema":{"fields":[null]}}`, `{"schema":{"fields":[{"type":"RECORD","fields":[null]}]}}`} {
		if _, err := ParseRawPage([]byte(raw)); err == nil {
			t.Fatal("null field accepted")
		}
	}

	badDec := NewRowDecoder([]*bigquery.TableFieldSchema{nil})
	for _, badJSON := range []string{"not-json", "{}", "nul", "null extra", "[1,"} {
		if _, err := badDec.Decode([]byte(badJSON)); !errors.Is(err, ErrBadJSON) {
			t.Errorf("Decode(%q) = %v, want ErrBadJSON", badJSON, err)
		}
		if _, err := badDec.LineCounts([]byte(badJSON), 10); !errors.Is(err, ErrBadJSON) {
			t.Errorf("LineCounts(%q) = %v, want ErrBadJSON", badJSON, err)
		}
	}

	for _, framed := range []string{"", "null", "[]", `[{"f":[{"v":"x"}]}]`} {
		if _, err := badDec.Decode([]byte(framed)); !errors.Is(err, ErrBadRow) {
			t.Errorf("Decode(%q) = %v, want ErrBadRow", framed, err)
		}
		if _, err := badDec.LineCounts([]byte(framed), 10); !errors.Is(err, ErrBadRow) {
			t.Errorf("LineCounts(%q) = %v, want ErrBadRow", framed, err)
		}
	}
}
