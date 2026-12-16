package app

import (
	"context"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

type inlineTestBackend struct {
	FakeBackend
	rawRows []byte
	rows    uint64
}

func (b *inlineTestBackend) Query(_ context.Context, _ bq.QueryRequest) (*bq.QueryResult, error) {
	return &bq.QueryResult{
		Statement: "SELECT",
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "id", Type: "INTEGER"},
			{Name: "payload", Type: "STRING"},
		}},
		TotalRows: b.rows,
		RawRows:   b.rawRows,
	}, nil
}

func makeInlineJSON(n, padLen int) []byte {
	pad := strings.Repeat("a", padLen)

	var sb strings.Builder

	sb.WriteByte('[')

	for i := range n {
		if i > 0 {
			sb.WriteByte(',')
		}

		sb.WriteString(`{"f":[{"v":"`)
		sb.WriteString(string(rune('0' + (i % 10))))
		sb.WriteString(`"},{"v":"`)
		sb.WriteString(pad)
		sb.WriteString(`"}]}`)
	}

	sb.WriteByte(']')

	return []byte(sb.String())
}

// TestInlineResultSpillBound checks the inline spill threshold: small inline
// results stay resident in MemoryStore, while payloads above inlineSpillBytes
// spill into SpillStore under the shared chunk budget while keeping
// Source == "inline" and supporting ParkCache.
func TestInlineResultSpillBound(t *testing.T) {
	small := makeInlineJSON(10, 16)
	if len(small) > inlineSpillBytes {
		t.Fatalf("control payload %d exceeds inlineSpillBytes %d", len(small), inlineSpillBytes)
	}

	large := makeInlineJSON(200, 512)
	if len(large) <= inlineSpillBytes {
		t.Fatalf("spilled payload %d did not cross inlineSpillBytes %d", len(large), inlineSpillBytes)
	}

	t.Run("under bound stays resident", func(t *testing.T) {
		be := &inlineTestBackend{rawRows: small, rows: 10}
		rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
		run := rn.Start(bq.QueryRequest{SQL: "SELECT 1"})

		defer run.Close()

		s := wait(t, run)
		if s.State != RunDone || s.Source != "inline" || s.Grid == nil {
			t.Fatalf("run = %+v", s)
		}

		if _, err := s.Grid.Row(0); err != nil {
			t.Fatal(err)
		}

		if got := s.Grid.ChunkLoads(); got != 0 {
			t.Errorf("small inline ChunkLoads = %d, want 0 (resident MemoryStore)", got)
		}
	})

	t.Run("over bound spills and parks cleanly", func(t *testing.T) {
		be := &inlineTestBackend{rawRows: large, rows: 200}
		rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
		run := rn.Start(bq.QueryRequest{SQL: "SELECT 1"})

		defer run.Close()

		s := wait(t, run)
		if s.State != RunDone || s.Source != "inline" || s.Grid == nil {
			t.Fatalf("run = %+v", s)
		}

		if rows, _, _ := s.Grid.Size(); rows != 200 {
			t.Fatalf("rows = %d, want 200", rows)
		}

		if _, err := s.Grid.Row(0); err != nil {
			t.Fatal(err)
		}

		if got := s.Grid.ChunkLoads(); got == 0 {
			t.Fatal("large inline ChunkLoads = 0, want > 0 (SpillStore)")
		}

		if st := s.Grid.CacheStats(); st.ChunkEntries == 0 {
			t.Fatalf("expected cached chunks after read, got %+v", st)
		}

		// While held by a reader, ParkCache leaves the cache warm.
		relHold, err := run.Hold()
		if err != nil {
			t.Fatal(err)
		}

		run.ParkCache()

		if st := s.Grid.CacheStats(); st.ChunkEntries == 0 {
			t.Fatal("ParkCache evicted chunks while a Hold was active")
		}

		relHold()

		// Unshared and unheld: ParkCache clears cached chunks and rows, and
		// re-reading transparently reloads and caches again.
		run.ParkCache()

		if st := s.Grid.CacheStats(); st != (results.CacheStats{}) {
			t.Fatalf("after ParkCache: %+v, want empty", st)
		}

		if _, err := s.Grid.Row(0); err != nil {
			t.Fatal(err)
		}

		if st := s.Grid.CacheStats(); st.ChunkEntries == 0 {
			t.Fatalf("after re-read following ParkCache: %+v, want repopulated", st)
		}
	})
}

// The entire first page forms one chunk. Only whole rows that fit can
// appear in the partial grid, and it must carry the sample warning.
func TestInlineSpillFitsWholeRows(t *testing.T) {
	const width = 40 << 10
	raw := makeInlineJSON(3, width)
	for _, want := range []int{1, 2, 3} {
		capBytes := int64(len(makeInlineJSON(want, width)))
		be := &inlineTestBackend{rawRows: raw, rows: 3}
		rn := NewRunner(RunnerOptions{
			Backend: be, Post: func(f func()) { f() }, SpillDir: t.TempDir(), MaxSpillBytes: capBytes,
		})
		r := rn.Start(bq.QueryRequest{})
		s := wait(t, r)
		if s.State != RunDone || r.spill == nil {
			t.Fatal(s.State, s.Err)
		}
		got := SnapshotCoverage(s)
		if got.Loaded != int64(want) || got.Sample != (want < 3) || r.spill.Bytes() != capBytes {
			t.Errorf("limit %d: coverage=%+v bytes=%d", capBytes, got, r.spill.Bytes())
		}
		r.Close()
	}
}
