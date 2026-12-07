//go:build darwin

package ui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// failingLists wraps the fake: child-job listings fail when fail is set
// (a user who may run queries but not list jobs), counting every call.
type failingLists struct {
	*app.FakeBackend
	fail  atomic.Bool
	calls atomic.Int64
}

func (f *failingLists) ListJobs(ctx context.Context, filter bq.JobFilter) (*bq.JobPage, error) {
	if filter.ParentJobID != "" {
		f.calls.Add(1)

		if f.fail.Load() {
			return nil, errors.New("jobs.list denied")
		}
	}

	return f.FakeBackend.ListJobs(ctx, filter)
}

// When a script's statements cannot be listed after it ended, the tree
// tries at most maxUnsettledListings times, then stops and says why
// under the tree (it listed every 2 s for as long as the run showed).
// Control: listings that succeed stop after the final one.
func TestListingRetryBound(t *testing.T) {
	defer func(d time.Duration) { scriptRefreshEvery = d }(scriptRefreshEvery)

	scriptRefreshEvery = 20 * time.Millisecond

	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "listings succeed", true: "listings fail"}[fail], func(t *testing.T) {
			fake := &app.FakeBackend{}
			jobs := &failingLists{FakeBackend: fake}

			var s *Shell

			onMain(t, func() {
				var err error

				s, err = NewShell(Options{
					Deterministic: true, Backend: fake, Queries: fake, Jobs: jobs,
					SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
				})
				if err != nil {
					t.Fatal(err)
				}
			})
			t.Cleanup(func() { onMain(t, func() { s.Close() }) })

			var script *app.Run

			onMain(t, func() {
				s.RunSQL(pickTestScript)
				script = s.Results.Current()
			})
			waitMain(t, "the script's statements listed", func() bool { return len(s.JobList().Rows()) >= 2 })

			jobs.fail.Store(fail)
			<-script.Done()

			if fail {
				waitMain(t, "the note under the tree", func() bool { return strings.HasPrefix(s.JobList().Note(), listingFailedNote) })
			} else {
				waitMain(t, "the final listing", func() bool { return len(s.JobList().Rows()) == 5 })
			}

			// Settled: no more listings.
			time.Sleep(200 * time.Millisecond)

			at := jobs.calls.Load()
			time.Sleep(time.Second)

			if more := jobs.calls.Load() - at; more != 0 {
				t.Errorf("%d more child listings in the second after the tree settled", more)
			}

			if !fail {
				onMain(t, func() {
					if note := s.JobList().Note(); note != "" {
						t.Errorf("note %q after listings that succeeded", note)
					}
				})
			}
		})
	}
}
