//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// newSlowShell builds a Shell over a fake backend whose calls take a
// while, so a run started in a test is still active on the next line.
func newSlowShell(t *testing.T) *Shell {
	t.Helper()

	fake := &app.FakeBackend{Latency: 2 * time.Second}

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          fake,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	return s
}

// Run Again in the Runs menu is ignored while a query runs, as Run is: it
// used to cancel the active run and start another.
func TestRunsRunAgainIsBlockedWhileRunning(t *testing.T) {
	s := newSlowShell(t)

	var (
		before, after int
		active, now   *app.Run
	)

	onMain(t, func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 10")
		active = s.Results.Current()
		s.Runs.runs = []store.Run{{SQL: "SELECT 1"}}
		before = s.BlockedRuns()
		s.Runs.RunAgain(0)
		after, now = s.BlockedRuns(), s.Results.Current()
		s.Stop()
	})

	if active == nil {
		t.Fatal("no run started")
	}

	if after != before+1 || now != active {
		t.Errorf("Run Again during a run: blocked %d → %d, same run %v", before, after, now == active)
	}
}
