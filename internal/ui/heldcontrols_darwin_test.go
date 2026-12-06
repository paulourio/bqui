//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
)

// A finished statement picked while its script runs: Run waits and Stop
// stops the script; once the script ends, Run and Stop follow it though
// the statement still shows.
func TestHeldScriptControls(t *testing.T) {
	hold := make(chan struct{})
	s, _, _ := newPanesShell(t, &app.FakeBackend{ProgressHold: hold, ProgressHoldStep: 3})

	var script *app.Run

	onMain(t, func() {
		s.RunSQL(pickTestScript)
		script = s.Results.Current()
	})

	// Held at the third step: two statements done, the third running.
	waitMain(t, "two finished statements", func() bool {
		rows := s.JobList().Rows()

		return len(rows) == 4 && rows[1].State == app.StatementDone
	})
	onMain(t, func() { s.JobList().Outline().Select(s.JobList().Item(0)) })
	waitMain(t, "statement 1 shown", func() bool { return s.HeldRun() == script })

	onMain(t, func() {
		if c := s.Controls(); c.Run || !c.Stop {
			t.Errorf("while the script runs: Run %v Stop %v", c.Run, c.Stop)
		}
	})

	close(hold)
	<-script.Done()

	waitMain(t, "Run and Stop after the script", func() bool {
		c := s.Controls()

		return c.Run && !c.Stop && s.HeldRun() == script
	})
}
