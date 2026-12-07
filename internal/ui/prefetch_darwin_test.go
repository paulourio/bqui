//go:build darwin

package ui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// slowJobs wraps the fake: child-job listings take listDelay, and
// child jobs' jobs.get waits for gate (the listing outlives the run; the reads outlive the listing).
type slowJobs struct {
	*app.FakeBackend
	listDelay time.Duration
	gate      chan struct{}
}

func (r *slowJobs) ListJobs(ctx context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	if f.ParentJobID != "" && r.listDelay > 0 {
		select {
		case <-time.After(r.listDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	return r.FakeBackend.ListJobs(ctx, f)
}

func (r *slowJobs) GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	if strings.HasPrefix(ref.JobID, "script_job_") {
		select {
		case <-r.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	return r.FakeBackend.GetJob(ctx, ref)
}

// A stage read in flight when the next listing starts keeps its fetcher
// slot and fills its row: no row keeps "…". listDelay 0 is the control,
// where no listing overtakes the reads.
func TestPrefetchSurvivesRelisting(t *testing.T) {
	for _, delay := range []time.Duration{0, 600 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			// Without plans in the listing, as R1 found it: the stage counts
			// come from jobs.get (a listing with plans reads none).
			fake := &app.FakeBackend{ListWithoutPlans: true}
			jobs := &slowJobs{FakeBackend: fake, listDelay: delay, gate: make(chan struct{})}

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
			t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

			var script *app.Run

			onMain(t, func() {
				s.RunSQL(pickTestScript)
				script = s.Results.Current()
			})

			waitMain(t, "the script run", func() bool { return script.Snapshot().State == app.RunDone })
			time.Sleep(2 * delay) // the final listing lands
			close(jobs.gate)
			waitMain(t, "the end pick", func() bool { return s.JobList().Picked() == 3 })

			onMain(t, func() { s.JobList().Outline().Select(s.JobList().Item(-1)) })
			waitMain(t, "the listing", func() bool { return s.Listing().Shown() })

			// Lost reads leave a cell at "…" for good: give the reads up to
			// 3 s to fill every cell.
			var cells []string

			for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				cells = cells[:0]

				onMain(t, func() {
					for i := range 4 {
						cells = append(cells, s.Listing().Plan.CellText(i, "stages").Text)
					}
				})

				if !slices.Contains(cells, stagesFetching) && !slices.Contains(cells, stagesUnknown) || time.Now().After(deadline) {
					break
				}
			}

			onMain(t, func() {
				t.Logf("delay %v: stage cells %q, fetching %d, pending %v", delay, cells, s.pick.fetching, s.pick.details.Pending)
			})

			for _, c := range cells {
				if c == stagesFetching || c == stagesUnknown {
					t.Errorf("delay %v: stage cells %q never filled", delay, cells)

					break
				}
			}
		})
	}
}
