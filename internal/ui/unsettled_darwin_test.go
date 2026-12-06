//go:build darwin

package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
)

// A statement BigQuery keeps listing RUNNING after its script was
// cancelled: the tree lists again until it settles; past
// maxUnsettledListings it says the state is unknown. Control: with no
// late listings the statement reads cancelled at once. At the real 2 s
// pace a refresh timer set while the script ran must not swallow the
// next listing (it did, and the tree kept the statement running).
func TestUnsettledListingBound(t *testing.T) {
	defer func(d time.Duration) { scriptRefreshEvery = d }(scriptRefreshEvery)

	pace := scriptRefreshEvery

	cases := []struct {
		name  string
		late  int
		want  string
		every time.Duration
	}{
		{"control", 0, app.StatementCancelled, 20 * time.Millisecond},
		{"settles", maxUnsettledListings / 2, app.StatementCancelled, 20 * time.Millisecond},
		{"past the bound", maxUnsettledListings * 4, app.StatementUnknown, 20 * time.Millisecond},
		{"settles at the real pace", 3, app.StatementCancelled, pace},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			scriptRefreshEvery = c.every

			f := &app.FakeBackend{ProgressHold: make(chan struct{}), LateChildListings: c.late}
			s, _, _ := newPanesShell(t, f)

			var run *app.Run

			onMain(t, func() {
				s.RunSQL(pickTestScript)
				run = s.Results.Current()
			})
			waitMain(t, "the first statement listed", func() bool { return len(s.JobList().Rows()) == 2 })
			onMain(t, s.Stop)
			<-run.Done()

			waitMain(t, "the statement's final state", func() bool {
				rows := s.JobList().Rows()

				return len(rows) == 2 && rows[1].State == c.want
			})

			if c.want == app.StatementUnknown {
				onMain(t, func() {
					if tip := s.JobList().Rows()[1].ToolTip; !strings.HasPrefix(tip, app.UnsettledNote) {
						t.Errorf("tooltip %q, want %q first", tip, app.UnsettledNote)
					}
				})
			}
		})
	}
}
