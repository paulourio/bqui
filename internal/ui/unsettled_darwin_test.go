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
// late listings the statement reads cancelled at once.
func TestUnsettledListingBound(t *testing.T) {
	defer func(d time.Duration) { scriptRefreshEvery = d }(scriptRefreshEvery)

	scriptRefreshEvery = 20 * time.Millisecond

	cases := []struct {
		name string
		late int
		want string
	}{
		{"control", 0, app.StatementCancelled},
		{"settles", maxUnsettledListings / 2, app.StatementCancelled},
		{"past the bound", maxUnsettledListings * 4, app.StatementUnknown},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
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
