package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// pagedBackend answers a query with a 2-row first page and a page token,
// and serves 2-row pages after it: pages more pages in all. total is the
// totalRows it reports (0: none, as an answer may leave it out).
type pagedBackend struct {
	FakeBackend
	pages int
	total uint64
}

func twoRows(a, b string) []byte {
	raw, _ := json.Marshal([]*bigquery.TableRow{
		{F: []*bigquery.TableCell{{V: a}}},
		{F: []*bigquery.TableCell{{V: b}}},
	})

	return raw
}

func (b *pagedBackend) Query(_ context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	ref := bq.JobRef{Project: req.Project, Location: "US", JobID: "paged-job"}
	if req.OnJob != nil {
		req.OnJob(ref)
	}

	res := &bq.QueryResult{
		Job: &ref, Statement: "SELECT", RawRows: twoRows("1", "2"), TotalRows: b.total,
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "x", Type: "INTEGER"}}},
	}
	if b.pages > 0 {
		res.PageToken = "page-1"
	}

	return res, nil
}

func (b *pagedBackend) ListJobRowsRaw(_ context.Context, _ bq.JobRef, token string, _ int64) (*bq.RawPage, error) {
	k, _ := strconv.Atoi(strings.TrimPrefix(token, "page-"))

	next := ""
	if k < b.pages {
		next = "page-" + strconv.Itoa(k+1)
	}

	return &bq.RawPage{Rows: twoRows("3", "4"), PageToken: next, TotalRows: b.total, JobComplete: true}, nil
}

// doneSnapshot runs r's runner options with an OnUpdate that keeps the
// first RunDone snapshot, and returns it.
func doneSnapshot(t *testing.T, opts RunnerOptions, req bq.QueryRequest) RunSnapshot {
	t.Helper()

	var (
		done    RunSnapshot
		sawDone atomic.Bool
	)

	opts.Post = func(fn func()) { fn() }
	opts.SpillDir = t.TempDir()
	opts.OnUpdate = func(r *Run) {
		if s := r.Snapshot(); s.State == RunDone && sawDone.CompareAndSwap(false, true) {
			done = s
		}
	}

	r := NewRunner(opts).Start(req)
	<-r.Done()
	t.Cleanup(r.Close)

	if !sawDone.Load() {
		t.Fatal("never saw the RunDone update")
	}

	return done
}

// A result whose first window fills while pages remain ends its run with
// More set: the partial window is a sample, not the whole result, also
// when the answer leaves totalRows out. The control, a result that fits
// the window, ends without More.
func TestRESTWindowEndsRunWithMore(t *testing.T) {
	for _, tc := range []struct {
		name         string
		pages, total int
		more         bool
	}{
		{"pages remain", 2, 6, true},
		{"pages remain, no total", 2, 0, true},
		{"fits the window", 0, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			be := &pagedBackend{pages: tc.pages, total: uint64(tc.total)}
			s := doneSnapshot(t, RunnerOptions{Backend: be, FetchWindow: 2},
				bq.QueryRequest{Project: "proj", SQL: "SELECT x FROM big"})

			rows, _, _ := s.Grid.Size()
			cov := SnapshotCoverage(s)

			if s.More != tc.more || cov.Sample != tc.more || rows != 2 {
				t.Fatalf("at RunDone: rows %d, More %v, Sample %v; want 2 rows, More and Sample %v",
					rows, s.More, cov.Sample, tc.more)
			}
		})
	}
}

// The Storage Read path likewise: a stream with more batches than the
// first window ends its run with More set; one that fits ends without.
func TestStorageWindowEndsRunWithMore(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows int
		more bool
	}{
		{"batches remain", 64, true},
		{"fits the window", 6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opener := func(context.Context, bq.TableRef) (StorageSession, error) {
				return fakeStorage{rows: tc.rows, perBlob: 8}, nil
			}

			s := doneSnapshot(t, RunnerOptions{
				Backend: &destBackend{}, Metadata: &FakeBackend{}, Storage: opener, FetchWindow: 8,
			}, bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 50000"})

			if s.Source != "storage" || s.More != tc.more || tc.more && !SnapshotCoverage(s).Sample {
				t.Fatalf("at RunDone: source %q, More %v, Sample %v; want More %v",
					s.Source, s.More, SnapshotCoverage(s).Sample, tc.more)
			}
		})
	}
}
