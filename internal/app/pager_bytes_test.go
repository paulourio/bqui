package app

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// A window is bounded by bytes as well as rows: rows of megabytes would
// otherwise fetch until the spill cap (8 GiB) before pausing.
func TestRunnerPausesOnFetchWindowBytes(t *testing.T) {
	const window = 64 << 10

	opener := func(context.Context, bq.TableRef) (StorageSession, error) {
		return fakeStorage{rows: 5000, perBlob: 50}, nil // ~10–20 KiB per batch
	}

	r := NewRunner(RunnerOptions{
		Backend: &destBackend{}, Metadata: &FakeBackend{}, Storage: opener,
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
		FetchWindow: 1 << 40, FetchWindowBytes: window,
	}).Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 5000"})

	waitFor(t, func() bool { s := r.Snapshot(); return s.Grid != nil && s.More && !s.LoadingMore })

	spilled := func() int64 {
		r.mu.Lock()
		defer r.mu.Unlock()

		return r.spill.Bytes()
	}

	first, _, _ := r.Snapshot().Grid.Size()
	if b := spilled(); first >= 5000 || b < window || b > 2*window {
		t.Fatalf("first window: %d rows, %d bytes (window %d)", first, b, window)
	}

	r.FetchMore(DefaultFetchWindow)
	waitFor(t, func() bool {
		s := r.Snapshot()
		n, _, _ := s.Grid.Size()

		return n > first && (!s.More || !s.LoadingMore)
	})

	if b := spilled(); b < 2*window || b > 3*window {
		t.Fatalf("second window ends at %d bytes (window %d)", b, window)
	}

	r.Close()
}
