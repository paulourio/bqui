package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// skipBackend answers like bq.Client does when it skipped a job's inline
// rows: no rows, no page token, the total known.
type skipBackend struct {
	FakeBackend

	dest bool        // report a destination table
	skip atomic.Bool // the last request's SkipJobRows
}

func (b *skipBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	b.skip.Store(req.SkipJobRows)

	res, err := b.FakeBackend.Query(ctx, req)
	if res != nil && res.Schema != nil && req.SkipJobRows {
		res.RawRows, res.PageToken, res.RowsSkipped = nil, "", true
		if b.dest {
			res.Destination = &bq.TableRef{Project: FakeProject, Dataset: "_anon", Table: "anon_skip"}
		}
	}

	return res, err
}

func TestRunnerSkipsJobRowsOnlyWithStorage(t *testing.T) {
	for _, storage := range []bool{false, true} {
		be := &skipBackend{dest: true}
		opts := RunnerOptions{Backend: be, Metadata: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()}

		if storage {
			opts.Storage = func(context.Context, bq.TableRef) (StorageSession, error) {
				return fakeStorage{rows: 3, perBlob: 2}, nil
			}
		}

		s := wait(t, NewRunner(opts).Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 3"}))

		if be.skip.Load() != storage {
			t.Errorf("storage=%v: SkipJobRows = %v", storage, be.skip.Load())
		}

		if storage && s.Source != "storage" {
			t.Errorf("skipped rows with a destination: source = %q", s.Source)
		}
	}
}

// Skipped rows of a job without a destination table (scripts) are paged
// over REST from the start.
func TestRunnerPagesSkippedRowsWithoutDestination(t *testing.T) {
	opener := func(context.Context, bq.TableRef) (StorageSession, error) {
		t.Error("no destination: Storage must not be opened")

		return nil, context.Canceled
	}

	r := NewRunner(RunnerOptions{
		Backend: &skipBackend{}, Metadata: &FakeBackend{}, Storage: opener,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	}).Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 5"})

	s := wait(t, r)
	if s.Err != nil || s.Source != "rest" {
		t.Fatalf("source = %q, err = %v", s.Source, s.Err)
	}

	waitFor(t, func() bool { return !r.Snapshot().LoadingMore })

	if rows, _, _ := r.Snapshot().Grid.Size(); rows != 5 {
		t.Fatalf("rows = %d, want 5", rows)
	}
}
