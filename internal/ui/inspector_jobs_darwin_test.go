//go:build darwin

package ui

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// stubJobs is the fake jobs backend counting jobs.get calls. With hold
// set, each call waits for hold to close or for its context, and records
// how its context ended; failNext fails the next call.
type stubJobs struct {
	*app.FakeBackend

	gets     atomic.Int32
	failNext atomic.Bool
	hold     chan struct{}

	mu    sync.Mutex
	ended map[string]error // job ID → ctx.Err() when its call returned
}

func (b *stubJobs) GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	b.gets.Add(1)

	if b.failNext.CompareAndSwap(true, false) {
		return nil, errors.New("stub: jobs.get failed")
	}

	if b.hold != nil {
		select {
		case <-b.hold:
		case <-ctx.Done():
		}
	}

	b.mu.Lock()
	b.ended[ref.JobID] = ctx.Err()
	b.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return b.FakeBackend.GetJob(ctx, ref)
}

// endedWith returns how the call for id ended and whether it has.
func (b *stubJobs) endedWith(id string) (error, bool) { //nolint:revive // test helper: the error is data
	b.mu.Lock()
	defer b.mu.Unlock()

	err, ok := b.ended[id]

	return err, ok
}

// jobsShell is a shell whose inspector loads jobs from a stubJobs.
func jobsShell(t *testing.T, hold chan struct{}) (*Shell, *stubJobs) {
	t.Helper()

	fake := &app.FakeBackend{}
	jobs := &stubJobs{FakeBackend: fake, hold: hold, ended: map[string]error{}}

	var (
		s   *Shell
		err error
	)

	dir := t.TempDir()

	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          jobs,
			SpillDir:      dir,
			Settings:      &store.Settings{BillingProject: "bqui-test"},
		})
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	return s, jobs
}

func seedRef(n string) bq.JobRef {
	return bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_seed_" + n}
}

// A newer job in the inspector cancels the previous job's fetch; only
// the newer one shows.
func TestShowJobCancelsSuperseded(t *testing.T) {
	hold := make(chan struct{})
	s, jobs := jobsShell(t, hold)
	p := s.Inspector
	a, b := seedRef("001"), seedRef("002")

	onMain(t, func() {
		p.ShowJob(a)
		p.ShowJob(b)
	})

	deadline := time.Now().Add(5 * time.Second)

	for {
		if err, ok := jobs.endedWith(a.JobID); ok {
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("the superseded fetch ended with %v, want context.Canceled", err)
			}

			break
		}

		if time.Now().After(deadline) {
			t.Fatal("the superseded fetch was not cancelled")
		}

		time.Sleep(10 * time.Millisecond)
	}

	if _, ok := jobs.endedWith(b.JobID); ok {
		t.Fatal("the newer fetch ended before its hold was released")
	}

	close(hold)
	waitJob(t, p)

	onMain(t, func() {
		if p.current.Name != b.JobID || p.job == nil || p.job.err != nil {
			t.Errorf("shows %q (job %+v), want %s loaded", p.current.Name, p.job, b.JobID)
		}
	})
}

// Control: a fetch that nothing supersedes is not cancelled.
func TestShowJobNotCancelledAlone(t *testing.T) {
	hold := make(chan struct{})
	s, jobs := jobsShell(t, hold)
	p := s.Inspector
	a := seedRef("001")

	onMain(t, func() { p.ShowJob(a) })
	time.Sleep(300 * time.Millisecond)

	if err, ok := jobs.endedWith(a.JobID); ok {
		t.Fatalf("the only fetch ended (%v) before its hold was released", err)
	}

	close(hold)
	waitJob(t, p)

	if err, _ := jobs.endedWith(a.JobID); err != nil {
		t.Errorf("the only fetch ended with %v", err)
	}

	onMain(t, func() {
		if p.current.Name != a.JobID || p.job == nil || p.job.err != nil {
			t.Errorf("shows %q (job %+v), want %s loaded", p.current.Name, p.job, a.JobID)
		}
	})
}
