package app

import (
	"maps"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// A view preview sends the request it is given: the byte limit stops a
// preview that would bill more, and the labels go with the job. The
// control without a limit runs.
func TestPreviewQueryObeysTheByteLimit(t *testing.T) {
	be := &dryRunBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	ref := viewRef(1)
	labels := map[string]string{"team": "data"}

	s := wait(t, rn.PreviewQuery(ref, bq.QueryRequest{Project: "bill", MaxBytesBilled: 1 << 20, Labels: labels}, PreviewQueryTimeout))
	if s.State != RunFailed || Explain(s.Err).Title != "Over the bytes-billed limit" {
		t.Errorf("over the limit: %v, %v (%q)", s.State, s.Err, Explain(s.Err).Title)
	}

	be.mu.Lock()
	sent := be.reqs[0]
	be.mu.Unlock()

	if sent.MaxBytesBilled != 1<<20 || !maps.Equal(sent.Labels, labels) || sent.Project != "bill" || sent.SQL != previewSQL(ref, results.DefaultPreviewRows) {
		t.Errorf("sent %+v", sent)
	}

	if s := wait(t, rn.PreviewQuery(ref, bq.QueryRequest{Project: "bill"}, PreviewQueryTimeout)); s.State != RunDone {
		t.Errorf("without a limit: %v, %v", s.State, s.Err)
	}
}
