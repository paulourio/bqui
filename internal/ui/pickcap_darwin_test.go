//go:build darwin

package ui

import (
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// A statement picked while its script runs stays picked by its job once
// the listing passes MaxChildJobs and drops the oldest jobs (shifting
// every index): the tree marks it at its new place, the child reopened
// when it finishes is the same job, and a sort edit targets that job.
// Control: a script under the cap keeps the index.
func TestPickSurvivesTheCap(t *testing.T) {
	for _, n := range []int{1200, 900} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			hold := make(chan struct{})
			s, _, _ := newPanesShell(t, &app.FakeBackend{ProgressHold: hold, ProgressHoldStep: 2})

			var script *app.Run

			onMain(t, func() {
				s.RunSQL("-- fake-fixture: many-" + strconv.Itoa(n) + "\nSELECT 1;\n")
				script = s.Results.Current()
			})

			// Held at the second step: a third of the statements done, the
			// next one running, and picked.
			running := n / 3
			waitMain(t, "the running statement listed", func() bool { return len(s.JobList().Rows()) == running+2 })

			var job string

			onMain(t, func() {
				job = s.StatementJob(running)
				s.JobList().Outline().Select(s.JobList().Item(running))
			})
			waitMain(t, "the running statement shown", func() bool { return s.HeldRun() == script && s.JobList().Picked() == running })

			close(hold)
			<-script.Done()

			want := running
			if n > app.MaxChildJobs {
				want -= n - app.MaxChildJobs // the oldest jobs left the listing
			}

			waitMain(t, "the final listing and the reopened statement", func() bool {
				cur := s.Results.Current()

				return len(s.JobList().Rows()) == min(n, app.MaxChildJobs)+1 && cur != nil &&
					cur.Snapshot().Job != nil && cur.Snapshot().Job.JobID == job && cur.Snapshot().State == app.RunDone
			})

			onMain(t, func() {
				if got := s.JobList().Picked(); got != want || s.StatementJob(got) != job {
					t.Errorf("tree marks statement %d (job %q), want %d (job %q)", got, s.StatementJob(got), want, job)
				}

				st, _, ok := s.pick.sortTarget(script.Snapshot().ID, s.Results.Current())
				if !ok || st.Ref.JobID != job {
					t.Errorf("sort target %q (ok %v), want %q", st.Ref.JobID, ok, job)
				}
			})
		})
	}
}
