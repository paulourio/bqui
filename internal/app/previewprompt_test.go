package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

func TestViewPromptFor(t *testing.T) {
	v := ViewPromptFor("VIEW", "my-project", 128)
	if v.Title != "This is a view" ||
		v.Body != "A view stores no rows, so its preview runs the view's query: up to 128 rows, billed to my-project, cancelled after 10 seconds." {
		t.Errorf("view prompt %+v", v)
	}

	mv := ViewPromptFor("MATERIALIZED_VIEW", "p", 1)
	if mv.Title != "This is a materialized view" ||
		mv.Body != "Its preview runs the materialized view's query: up to 1 row, billed to p, cancelled after 10 seconds." {
		t.Errorf("materialized view prompt %+v", mv)
	}
}

func TestEstimateText(t *testing.T) {
	for _, tc := range []struct {
		bytes, limit int64
		err          error
		want         string
	}{
		{FakeDryRunBytes, 0, nil, "Scans about 1.21 TiB (dry run). LIMIT does not reduce what a view's query reads."},
		{FakeDryRunBytes, FakeDryRunBytes, nil, "Scans about 1.21 TiB (dry run). LIMIT does not reduce what a view's query reads."},
		{
			FakeDryRunBytes, 100 << 30, nil,
			"Scans about 1.21 TiB (dry run). LIMIT does not reduce what a view's query reads. Your limit of 100.00 GiB would stop this query.",
		},
		{
			0, 0, fmt.Errorf("app: the dry run took longer than 10s: %w", context.DeadlineExceeded),
			"Could not estimate the scan: the dry run took more than 10 seconds.",
		},
		{
			0, 1 << 20, &bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied: Table p:d.t"},
			"Could not estimate the scan: " + Explain(&bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied: Table p:d.t"}).Title + ".",
		},
		{0, 0, errors.New("boom"), "Could not estimate the scan: boom."},
	} {
		if got := EstimateText(PreviewPlan{Bytes: tc.bytes}, tc.limit, tc.err); got != tc.want {
			t.Errorf("EstimateText(%d, %d, %v) = %q, want %q", tc.bytes, tc.limit, tc.err, got, tc.want)
		}
	}
}
