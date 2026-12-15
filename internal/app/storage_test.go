package app

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
)

// stallingStorage opens cleanly, then blocks RawBatches until ctx ends.
type stallingStorage struct{}

func (stallingStorage) RawBatches(ctx context.Context) iter.Seq2[bqstorage.RawBatch, error] {
	return func(yield func(bqstorage.RawBatch, error) bool) {
		<-ctx.Done()
		yield(bqstorage.RawBatch{}, ctx.Err())
	}
}

func (stallingStorage) DecodeRows([]results.Field, []byte) ([][]any, error) { return nil, nil }
func (stallingStorage) DecodeRecord([]byte) (arrow.RecordBatch, error) {
	return nil, errors.New("stallingStorage: unexpected decode")
}
func (stallingStorage) Schema() *arrow.Schema { return nil }
func (stallingStorage) EstimatedRows() int64  { return 1000 }
func (stallingStorage) EstimatedBytes() int64 { return 1 << 20 }

// fallbackQueryBackend returns a destination-table query whose inline rows
// were skipped (when SkipJobRows is set), and serves getQueryResults pages
// for REST fallback.
type fallbackQueryBackend struct {
	FakeBackend

	skipCalls atomic.Int32
	restPages atomic.Int32
}

func (b *fallbackQueryBackend) Query(_ context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if req.SkipJobRows {
		b.skipCalls.Add(1)
	}

	job := bq.JobRef{Project: "p", Location: "US", JobID: "job_fb"}
	dest := bq.TableRef{Project: "p", Dataset: "_anon", Table: "anon_fb"}

	res := &bq.QueryResult{
		Job: &job, Statement: "SELECT", Schema: FakeOrdersSchema(),
		TotalRows: 3, Destination: &dest, RowsSkipped: req.SkipJobRows,
	}
	if !req.SkipJobRows {
		res.RawRows = encodeFakeOrderRows(3)
	}

	return res, nil
}

func (b *fallbackQueryBackend) GetJob(_ context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	return &bigquery.Job{
		JobReference: &bigquery.JobReference{ProjectId: ref.Project, Location: ref.Location, JobId: ref.JobID},
		Status:       &bigquery.JobStatus{State: "DONE"},
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
			Query:            "SELECT * FROM orders LIMIT 3",
			DestinationTable: &bigquery.TableReference{ProjectId: "p", DatasetId: "_anon", TableId: "anon_fb"},
		}},
		Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{StatementType: "SELECT"}},
	}, nil
}

func (b *fallbackQueryBackend) GetTable(_ context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	return &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: ref.Project, DatasetId: ref.Dataset, TableId: ref.Table},
		Type:           "TABLE", Schema: FakeOrdersSchema(), NumRows: 3, NumBytes: 3 * (64 << 10),
	}, nil
}

func (b *fallbackQueryBackend) ResultPageRaw(_ context.Context, _ bq.JobRef, _ string, _ int64) (*bq.RawPage, error) {
	b.restPages.Add(1)

	return &bq.RawPage{
		Schema: FakeOrdersSchema(), Rows: encodeFakeOrderRows(3), TotalRows: 3, JobComplete: true,
	}, nil
}

func encodeFakeOrderRows(n int) []byte {
	raw, err := bq.EncodeRows(fakeOrderRows(0, n))
	if err != nil {
		panic(err)
	}

	return raw
}

// TestStorageFallbackAcrossReaders verifies that when Storage Read stalls
// (session open or first batch), Preview, execute, and OpenJob fall back to
// REST within StorageStartTimeout, skip Storage while in cool-down, and retry
// Storage once the cool-down expires.
func TestStorageFallbackAcrossReaders(t *testing.T) {
	t.Run("execute falls back to getQueryResults and cools down", func(t *testing.T) {
		be := &fallbackQueryBackend{}

		var opens atomic.Int32

		rn := NewRunner(RunnerOptions{
			Backend: be, Metadata: be, Jobs: be,
			Storage: func(ctx context.Context, _ bq.TableRef) (StorageSession, error) {
				opens.Add(1)
				<-ctx.Done()

				return nil, ctx.Err()
			},
			StorageStartTimeout: 40 * time.Millisecond,
			StorageCooldown:     time.Minute,
			Post:                func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		s1 := wait(t, rn.Start(bq.QueryRequest{Project: "p", SQL: "SELECT * FROM orders LIMIT 3"}))
		if s1.State != RunDone || s1.Source != "rest" || s1.Grid == nil || s1.FetchErr != nil {
			t.Fatalf("first query: state %v, source %q, err %v, fetchErr %v", s1.State, s1.Source, s1.Err, s1.FetchErr)
		}

		if rows, _, _ := s1.Grid.Size(); rows != 3 {
			t.Fatalf("first query rows = %d, want 3", rows)
		}

		// During cool-down: SkipJobRows is false so small results stay inline without Storage.
		s2 := wait(t, rn.Start(bq.QueryRequest{Project: "p", SQL: "SELECT * FROM orders LIMIT 3"}))
		if s2.State != RunDone || s2.Source != "inline" || s2.Grid == nil {
			t.Fatalf("second query during cool-down: state %v, source %q, err %v", s2.State, s2.Source, s2.Err)
		}

		if opens.Load() != 1 || be.skipCalls.Load() != 1 || be.restPages.Load() != 1 {
			t.Errorf("opens=%d skipCalls=%d restPages=%d, want 1/1/1", opens.Load(), be.skipCalls.Load(), be.restPages.Load())
		}
	})

	t.Run("OpenJob falls back to getQueryResults on first-batch stall", func(t *testing.T) {
		be := &fallbackQueryBackend{}

		var opens atomic.Int32

		rn := NewRunner(RunnerOptions{
			Backend: be, Metadata: be, Jobs: be,
			Storage: func(context.Context, bq.TableRef) (StorageSession, error) {
				opens.Add(1)

				return stallingStorage{}, nil
			},
			StorageStartTimeout: 40 * time.Millisecond,
			StorageCooldown:     time.Minute,
			Post:                func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		ref := bq.JobRef{Project: "p", Location: "US", JobID: "job_fb"}

		s1 := wait(t, rn.OpenJob(ref))
		if s1.State != RunDone || s1.Source != "rest" || s1.Grid == nil || s1.FetchErr != nil {
			t.Fatalf("OpenJob 1: state %v, source %q, err %v, fetchErr %v", s1.State, s1.Source, s1.Err, s1.FetchErr)
		}

		s2 := wait(t, rn.OpenJob(ref))
		if s2.State != RunDone || s2.Source != "rest" || s2.Grid == nil {
			t.Fatalf("OpenJob 2: state %v, source %q, err %v", s2.State, s2.Source, s2.Err)
		}

		if opens.Load() != 1 || be.restPages.Load() != 2 {
			t.Errorf("opens=%d (want 1), restPages=%d (want 2)", opens.Load(), be.restPages.Load())
		}
	})

	t.Run("wide Preview falls back and retries after cool-down expires", func(t *testing.T) {
		meta := &previewMeta{rows: 50, rowBytes: 64 << 10}

		var (
			opens atomic.Int32
			fail  atomic.Bool
		)

		fail.Store(true)

		opener := func(ctx context.Context, _ bq.TableRef) (StorageSession, error) {
			opens.Add(1)
			if fail.Load() {
				<-ctx.Done()

				return nil, ctx.Err()
			}

			return fakeStorage{rows: 50, perBlob: 50}, nil
		}

		rn := NewRunner(RunnerOptions{
			Backend: &FakeBackend{}, Metadata: meta,
			Storage: opener, PreviewStorage: opener,
			StorageStartTimeout: 30 * time.Millisecond,
			StorageCooldown:     80 * time.Millisecond,
			Post:                func(fn func()) { fn() }, SpillDir: t.TempDir(),
		})

		s1 := wait(t, rn.PreviewTable(previewRef, meta.table()))
		if s1.State != RunDone || s1.Source != "rest" || s1.FetchErr != nil {
			t.Fatalf("preview 1: state %v, source %q, err %v, fetchErr %v", s1.State, s1.Source, s1.Err, s1.FetchErr)
		}

		// Inside cool-down: skips Storage immediately.
		s2 := wait(t, rn.PreviewTable(previewRef, meta.table()))
		if s2.State != RunDone || s2.Source != "rest" || opens.Load() != 1 {
			t.Fatalf("preview 2 (in cool-down): source %q, opens %d (want 1)", s2.Source, opens.Load())
		}

		// After cool-down expires: Storage is tried again and succeeds.
		fail.Store(false)
		time.Sleep(100 * time.Millisecond)

		s3 := wait(t, rn.PreviewTable(previewRef, meta.table()))
		if s3.State != RunDone || s3.Source != "storage" || opens.Load() != 2 {
			t.Fatalf("preview 3 (after cool-down): state %v, source %q, opens %d (want 2), err %v",
				s3.State, s3.Source, opens.Load(), s3.Err)
		}
	})
}

// TestPreviewEarlySessionCancelledOnREST ensures the speculative Storage open
// started when preview metadata is unknown is cancelled immediately when the
// table turns out to use tabledata.list instead of leaking until timeout.
func TestPreviewEarlySessionCancelledOnREST(t *testing.T) {
	meta := &previewMeta{rows: 50, rowBytes: 200}
	cancelled := make(chan struct{}, 1)

	opener := func(ctx context.Context, _ bq.TableRef) (StorageSession, error) {
		<-ctx.Done()
		cancelled <- struct{}{}

		return nil, ctx.Err()
	}

	rn := NewRunner(RunnerOptions{
		Backend: &FakeBackend{}, Metadata: meta,
		Storage: opener, PreviewStorage: opener,
		StorageStartTimeout: 5 * time.Second,
		Post:                func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	s := wait(t, rn.Preview(previewRef))
	if s.State != RunDone || s.Source != "rest" {
		t.Fatalf("preview: state %v, source %q, err %v", s.State, s.Source, s.Err)
	}

	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("early Storage open was not cancelled when preview chose tabledata.list")
	}
}

func TestStorageFallbackClassification(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		fallback bool
		cooldown bool
	}{
		{"nil", nil, false, false},
		{"storage timeout", fmt.Errorf("wrap: %w", ErrStorageTimeout), true, true},
		{"deadline exceeded", fmt.Errorf("wrap: %w", context.DeadlineExceeded), true, true},
		{"wrapped grpc unavailable", fmt.Errorf("bqstorage: %w", status.Error(codes.Unavailable, "down")), true, true},
		{"wrapped grpc unimplemented", fmt.Errorf("bqstorage: %w", status.Error(codes.Unimplemented, "no")), true, true},
		{"missing readsessions.create", errors.New("rpc error: code = PermissionDenied desc = User does not have bigquery.readsessions.create permission"), true, true},
		{"required partition filter", errors.New("Cannot query over table 'p.d.t' without a filter over column(s) 'dt' that can be used for partition elimination"), true, false},
		{"generic permission denied", status.Error(codes.PermissionDenied, "denied"), false, false},
		{"not found", status.Error(codes.NotFound, "gone"), false, false},
		{"canceled", context.Canceled, false, false},
	}

	for _, tc := range cases {
		fb, cd := storageFallback(tc.err)
		if fb != tc.fallback || cd != tc.cooldown {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", tc.name, fb, cd, tc.fallback, tc.cooldown)
		}
	}
}
