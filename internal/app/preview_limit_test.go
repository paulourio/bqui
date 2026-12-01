package app

import (
	"errors"
	"maps"
	"slices"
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

	if sent.MaxBytesBilled != 1<<20 || !maps.Equal(sent.Labels, PreviewLabels(labels, ref)) || sent.Project != "bill" || sent.SQL != previewSQL(ref, results.DefaultPreviewRows) {
		t.Errorf("sent %+v", sent)
	}

	if s := wait(t, rn.PreviewQuery(ref, bq.QueryRequest{Project: "bill"}, PreviewQueryTimeout)); s.State != RunDone {
		t.Errorf("without a limit: %v, %v", s.State, s.Err)
	}
}

// Both preview job paths carry the user's labels and bqui's: a view's
// query (from its request) and a table's LIMIT query without Storage
// (from SetPreviewBase). A failing base fails the table preview.
func TestPreviewJobsCarryLabels(t *testing.T) {
	be := &dryRunBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	user := map[string]string{"team": "data", LabelOp: "mine"}

	rn.SetPreviewBase(func(bq.TableRef) (bq.QueryRequest, error) {
		return bq.QueryRequest{Project: "bill", Labels: maps.Clone(user)}, nil
	})

	view, table := viewRef(1), bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "Events"}

	wait(t, rn.PreviewQuery(view, bq.QueryRequest{Project: "bill", Labels: maps.Clone(user)}, PreviewQueryTimeout))
	wait(t, rn.Preview(table))

	be.mu.Lock()
	sent := slices.Clone(be.reqs)
	be.mu.Unlock()

	if len(sent) != 2 {
		t.Fatalf("%d requests", len(sent))
	}

	for i, ref := range []bq.TableRef{view, table} {
		want := map[string]string{"team": "data", LabelOp: "preview", LabelObject: labelValue(ref.String())}
		if !maps.Equal(sent[i].Labels, want) || sent[i].Project != "bill" {
			t.Errorf("%s: sent %v to %q, want %v", ref, sent[i].Labels, sent[i].Project, want)
		}
	}

	rn.SetPreviewBase(func(bq.TableRef) (bq.QueryRequest, error) { return bq.QueryRequest{}, errors.New("bad labels") })

	if s := wait(t, rn.Preview(table)); s.State != RunFailed {
		t.Errorf("failing base: %v", s.State)
	}
}
