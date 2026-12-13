package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/option"

	"github.com/paulourio/bqui/internal/bq"
)

// stopServer is a BigQuery whose jobs.query names its job only after
// delay, as jobs.query does after up to firstWait, and whose jobs.cancel
// takes cancelDelay. It counts the cancels that completed.
type stopServer struct {
	delay, cancelDelay time.Duration
	arrived            chan struct{}
	cancels            atomic.Int32
}

func (s *stopServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	w.Header().Set("Content-Type", "application/json")

	switch {
	case strings.HasSuffix(r.URL.Path, "/cancel"):
		time.Sleep(s.cancelDelay)
		s.cancels.Add(1)
		_, _ = io.WriteString(w, `{"job":{"jobReference":{"projectId":"p","jobId":"job-late","location":"US"}}}`)
	case strings.HasSuffix(r.URL.Path, "/queries"):
		select {
		case s.arrived <- struct{}{}:
		default:
		}

		time.Sleep(s.delay)
		_, _ = io.WriteString(w, `{"jobReference":{"projectId":"p","jobId":"job-late","location":"US"},"jobComplete":false}`)
	default:
		http.NotFound(w, r)
	}
}

func stopClient(t *testing.T, h http.Handler) *bq.Client {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	c, err := bq.New(context.Background(), bq.Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/bigquery/v2/"),
			option.WithHTTPClient(srv.Client()),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// Stop before BigQuery named the job, then quit: FinishStops returns only
// once the job named after Stop was cancelled in BigQuery. A tracker with
// nothing under way returns at once, and one whose ctx has ended returns
// its error without waiting.
func TestFinishStopsWaitsForLateJobCancel(t *testing.T) {
	srv := &stopServer{delay: 400 * time.Millisecond, cancelDelay: 200 * time.Millisecond, arrived: make(chan struct{}, 1)}
	stops := &StopTracker{}
	rn := NewRunner(RunnerOptions{
		Backend: stopClient(t, srv), Post: func(fn func()) { fn() }, SpillDir: t.TempDir(), Stops: stops,
	})

	quick, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	if err := rn.FinishStops(quick); err != nil || rn.PendingStops() != 0 {
		t.Fatalf("no run: FinishStops = %v, pending %d; want nil at once", err, rn.PendingStops())
	}

	run := rn.Start(bq.QueryRequest{Project: "p", SQL: "SELECT 1"})
	defer run.Close()

	<-srv.arrived
	time.Sleep(100 * time.Millisecond)
	run.Cancel()

	if n := rn.PendingStops(); n != 1 {
		t.Fatalf("after Stop: pending %d, want 1 (one run)", n)
	}

	expired, cancelExpired := context.WithCancel(t.Context())
	cancelExpired()

	start := time.Now()
	if err := rn.FinishStops(expired); !errors.Is(err, context.Canceled) || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("expired ctx: FinishStops = %v after %v, want context.Canceled at once", err, time.Since(start))
	}

	wait, cancelWait := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancelWait()

	if err := rn.FinishStops(wait); err != nil {
		t.Fatalf("FinishStops = %v", err)
	}

	if n := srv.cancels.Load(); n != 1 {
		t.Fatalf("FinishStops returned with %d completed jobs.cancel, want 1", n)
	}

	if n := rn.PendingStops(); n != 0 {
		t.Fatalf("pending %d after FinishStops", n)
	}
}

// StopAll stops every running run as quitting does: each one's job is
// cancelled and FinishStops waits for it. A finished run is left alone.
func TestStopAllCancelsRunningRuns(t *testing.T) {
	ref := bq.JobRef{Project: "proj", Location: "US", JobID: "job_7"}
	be := &cancelBackend{FakeBackend: &FakeBackend{}, cancels: make(chan bq.JobRef, 4)}
	inQuery := make(chan struct{}, 2)
	be.query = func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
		if req.SQL == "SELECT 1" {
			return be.FakeBackend.Query(ctx, req)
		}

		req.OnJob(ref)
		inQuery <- struct{}{}
		<-ctx.Done()

		return nil, ctx.Err()
	}

	stops := &StopTracker{}
	rn := NewRunner(RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(), Stops: stops})

	done := rn.Start(bq.QueryRequest{Project: "proj", SQL: "SELECT 1"})
	<-done.Done()

	running := rn.Start(bq.QueryRequest{Project: "proj", SQL: "SELECT slow"})
	<-inQuery

	rn.StopAll()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := rn.FinishStops(ctx); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-be.cancels:
		if got != ref {
			t.Fatalf("CancelJob(%+v), want %+v", got, ref)
		}
	default:
		t.Fatal("FinishStops returned before CancelJob")
	}

	if s := running.Snapshot().State; s != RunCancelled {
		t.Errorf("running run is %v after StopAll, want cancelled", s)
	}

	if s := done.Snapshot().State; s != RunDone {
		t.Errorf("finished run is %v after StopAll, want done", s)
	}

	select {
	case got := <-be.cancels:
		t.Fatalf("CancelJob(%+v) for the finished run", got)
	default:
	}

	running.Close()
	done.Close()
}

// Once a quit began, a run started on any runner sharing the tracker
// fails at once with ErrQuitting and sends nothing, and the runs still
// going are stopped. The control: a run before the quit completes.
func TestBeginQuitRefusesNewRuns(t *testing.T) {
	be := &cancelBackend{FakeBackend: &FakeBackend{}, cancels: make(chan bq.JobRef, 4)}

	var queries atomic.Int32

	inQuery := make(chan struct{}, 1)
	be.query = func(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
		if err := ctx.Err(); err != nil {
			return nil, err // as bq.Client does: a cancelled query sends nothing
		}

		queries.Add(1)

		if req.SQL == "SELECT 1" {
			return be.FakeBackend.Query(ctx, req)
		}

		req.OnJob(bq.JobRef{Project: "proj", Location: "US", JobID: "job_q"})
		inQuery <- struct{}{}
		<-ctx.Done()

		return nil, ctx.Err()
	}

	stops := &StopTracker{}
	opts := RunnerOptions{Backend: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir(), Stops: stops}
	rn, other := NewRunner(opts), NewRunner(opts)

	before := rn.Start(bq.QueryRequest{Project: "proj", SQL: "SELECT 1"})
	<-before.Done()
	defer before.Close()

	if s := before.Snapshot(); s.State != RunDone {
		t.Fatalf("before the quit: %v (%v)", s.State, s.Err)
	}

	going := other.Start(bq.QueryRequest{Project: "proj", SQL: "SELECT slow"})
	defer going.Close()
	<-inQuery

	stops.BeginQuit()
	<-going.Done()

	if s := going.Snapshot().State; s != RunCancelled {
		t.Errorf("the run going at the quit is %v, want cancelled", s)
	}

	sent := queries.Load()
	late := rn.Start(bq.QueryRequest{Project: "proj", SQL: "SELECT slow"})
	defer late.Close()

	select {
	case <-late.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("a run started during the quit still runs (queries sent %d → %d)", sent, queries.Load())
	}

	if s := late.Snapshot(); s.State != RunFailed || !errors.Is(s.Err, ErrQuitting) || queries.Load() != sent {
		t.Fatalf("a run started during the quit: %v (%v), queries sent %d → %d; want failed with ErrQuitting, none sent",
			s.State, s.Err, sent, queries.Load())
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := stops.Wait(ctx); err != nil || rn.Busy() || other.Busy() {
		t.Fatalf("Wait = %v, busy %v %v", err, rn.Busy(), other.Busy())
	}
}
