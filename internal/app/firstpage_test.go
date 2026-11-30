package app

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

// badFirstPageBackend answers like the fake but with an inline first page
// whose row does not fit the schema (one cell of five).
type badFirstPageBackend struct{ *FakeBackend }

func (b badFirstPageBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	res, err := b.FakeBackend.Query(ctx, req)
	if res != nil && res.Schema != nil {
		res.RawRows = []byte(`[{"f":[{"v":"x"}]}]`)
	}

	return res, err
}

// TestStorageRunSkipsFirstPageDecode checks that a Storage result does not
// decode the inline first page, which it never shows: the run reads the
// destination table even when that page does not fit the schema.
func TestStorageRunSkipsFirstPageDecode(t *testing.T) {
	const rows = 5000

	fs, err := NewFakeStorage(t.TempDir(), rows, 1000)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	be := &FakeBackend{StorageResults: true}
	rn := NewRunner(RunnerOptions{
		Backend: badFirstPageBackend{be}, Metadata: be, Storage: fs.Opener(), Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT order_id, created_at, customer, items, total FROM orders_storage LIMIT 5000"})
	t.Cleanup(r.Close)

	if s := wait(t, r); s.State != RunDone || s.Source != "storage" {
		t.Fatalf("run %v from %q: %v", s.State, s.Source, s.Err)
	}

	waitFor(t, func() bool { _, _, done := r.Snapshot().Grid.Size(); return done })

	if n, _, _ := r.Snapshot().Grid.Size(); n != rows {
		t.Fatalf("rows = %d", n)
	}
}

// TestInlineRunDecodesFirstPage is the control: an inline result shows
// the first page, so a row that does not fit fails the run.
func TestInlineRunDecodesFirstPage(t *testing.T) {
	be := &FakeBackend{}
	rn := NewRunner(RunnerOptions{Backend: badFirstPageBackend{be}, Metadata: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	r := rn.Start(bq.QueryRequest{SQL: "SELECT order_id, created_at, customer, items, total FROM orders LIMIT 1"})
	t.Cleanup(r.Close)

	if s := wait(t, r); s.State != RunFailed {
		t.Fatalf("run %v (%v), want failed", s.State, s.Err)
	}
}
