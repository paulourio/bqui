package app

import (
	"context"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

// fastJobBackend answers a query at once with a job whose rows are in a
// destination table (as for a LIMIT preview of wide rows).
type fastJobBackend struct{ FakeBackend }

func (*fastJobBackend) Query(context.Context, bq.QueryRequest) (*bq.QueryResult, error) {
	job := bq.JobRef{Project: "p", JobID: "job_preview", Location: "US"}

	return &bq.QueryResult{
		Job: &job, Statement: "SELECT", Schema: FakeOrdersSchema(), TotalRows: 500, RowsSkipped: true,
		Destination: &bq.TableRef{Project: "p", Dataset: "_anon", Table: "anon_preview"},
	}, nil
}

// The view preview timeout bounds the query: rows already found are not
// cancelled while the window loads (a long_array preview failed after
// showing its first rows at 6.75 s).
func TestPreviewQueryTimeoutCoversQueryOnly(t *testing.T) {
	slow := &countingOpener{rows: 500, perBlob: 50, delay: 300 * time.Millisecond}
	rn := NewRunner(RunnerOptions{
		Backend: &fastJobBackend{}, Metadata: &FakeBackend{}, Storage: slow.open,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	s := wait(t, rn.PreviewQuery(previewRef, bq.QueryRequest{Project: "p"}, 100*time.Millisecond))
	if s.Err != nil || s.State != RunDone {
		t.Fatalf("state %v, err %v; want the preview loaded after its query finished in time", s.State, s.Err)
	}
}
