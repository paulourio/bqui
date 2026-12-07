//go:build darwin

package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// newPanesShell builds a Shell over fake and writes two query files.
func newPanesShell(t *testing.T, fake *app.FakeBackend) (s *Shell, a, b string) {
	t.Helper()

	dir := t.TempDir()
	a, b = filepath.Join(dir, "a.sql"), filepath.Join(dir, "b.sql")

	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("SELECT 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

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

	// Each Shell runs an editor page and may list a script: close the
	// ones a test left open, so a test binary does not pile up windows
	// and main-thread work (the ui binary timed out in vm-test).
	t.Cleanup(func() {
		onMain(t, func() {
			if !s.closed {
				// Close stops the Shell's work (a script's listing goes on
				// refreshing otherwise); closing the window alone does not.
				s.Close()
				objc.Msg(s.Window, "close")
			}
		})
	})

	return s, a, b
}

func openOnMain(t *testing.T, s *Shell, path string) {
	t.Helper()
	onMain(t, func() { s.OpenQuery(path) })

	if got := s.Workspace.Tab().File; got != path {
		t.Fatalf("open query %q, want %q", got, path)
	}
}

// TestPanesFollowOpenQuery: a query's run and tab come back when it is
// opened again; a query that never ran shows empty panes on Lineage, or
// on Results with lineage off.
func TestPanesFollowOpenQuery(t *testing.T) {
	s, a, b := newPanesShell(t, &app.FakeBackend{})

	openOnMain(t, s, a)

	var runA *app.Run

	onMain(t, func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 100")
		runA = s.Results.Current()
	})
	waitDone(t, runA)

	var srcA chartSource

	onMain(t, func() {
		s.SelectTab(TabJSON)
		srcA = s.Chart.src
	})

	if srcA.FileID == "" {
		t.Fatalf("A's chart source names no file: %+v", srcA)
	}

	openOnMain(t, s, b)
	onMain(t, func() {
		if s.Results.Current() != nil {
			t.Error("B shows A's run")
		}

		if got := s.SelectedTab(); got != TabLineage {
			t.Errorf("B opened on tab %d, want Lineage", got)
		}

		if !slices.Contains(s.ParkedRuns(), runA) {
			t.Error("A's run is not parked")
		}

		if s.Chart.run != nil || s.JSON.grid != nil {
			t.Error("the Chart or JSON tab still shows A's run")
		}

		if s.Plan.plan != nil {
			t.Error("the Plan tab still shows A's plan")
		}
	})

	openOnMain(t, s, a)
	onMain(t, func() {
		if s.Results.Current() != runA {
			t.Error("A's run did not come back")
		}

		if got := s.SelectedTab(); got != TabJSON {
			t.Errorf("A came back on tab %d, want JSON", got)
		}

		if s.JSON.grid == nil || s.JSON.grid != runA.Snapshot().Grid {
			t.Error("the JSON tab does not show A's rows again")
		}

		// The run's file entry is gone once it finished: the chart keeps
		// A's file picks only if the parked source came back.
		if s.Chart.run != runA || s.Chart.src != srcA {
			t.Errorf("chart source %+v after the switch, want %+v", s.Chart.src, srcA)
		}

		if len(s.ParkedRuns()) != 0 {
			t.Errorf("%d runs still parked; A's went back to the panes", len(s.ParkedRuns()))
		}
	})

	// Lineage off: a query with nothing parked opens on Results.
	onMain(t, func() {
		s.lineageOn = false
		s.setLineageTab(false)
		s.DropParkedRuns()
	})
	openOnMain(t, s, b)
	onMain(t, func() {
		if got := s.SelectedTab(); got != TabResults {
			t.Errorf("lineage off: B opened on tab %d, want Results", got)
		}
	})
}

// TestPanesKeepRunningQuery: opening another query leaves a running query
// going, and another query can run meanwhile.
func TestPanesKeepRunningQuery(t *testing.T) {
	hold := make(chan struct{})
	s, a, b := newPanesShell(t, &app.FakeBackend{QueryHold: hold})

	openOnMain(t, s, a)

	var runA, runB *app.Run

	onMain(t, func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 100")
		runA = s.Results.Current()
	})

	openOnMain(t, s, b)
	onMain(t, func() {
		if !runGoing(runA) {
			t.Fatalf("A's run stopped when B opened: %v", runA.Snapshot().State)
		}

		if !s.Controls().Run {
			t.Error("Run is disabled in B while A runs in the background")
		}

		s.RunSQL("SELECT order_id FROM orders LIMIT 101")
		runB = s.Results.Current()
	})

	if runB == nil || runB == runA {
		t.Fatal("B did not start its own run")
	}

	close(hold)
	waitDone(t, runA)
	waitDone(t, runB)

	if st := runA.Snapshot().State; st != app.RunDone {
		t.Fatalf("A's run ended %v, want done", st)
	}

	openOnMain(t, s, a)
	onMain(t, func() {
		if s.Results.Current() != runA {
			t.Error("A's finished run did not come back")
		}
	})
}

// TestPanesRunningCap: Run is refused at MaxRunningQueries, with a control
// one under it.
func TestPanesRunningCap(t *testing.T) {
	hold := make(chan struct{})
	defer close(hold)

	s, _, _ := newPanesShell(t, &app.FakeBackend{QueryHold: hold})

	onMain(t, func() {
		for i := range app.MaxRunningQueries - 1 {
			key := "doc" + strconv.Itoa(i)
			s.RunSQL("SELECT order_id FROM orders LIMIT 100")
			s.parkPanes(key) // as opening another query would
		}

		if s.tooManyRunning() {
			t.Fatal("control: refused one under the cap")
		}

		s.RunSQL("SELECT order_id FROM orders LIMIT 100")

		if s.Results.Current() == nil {
			t.Fatal("the run at the cap did not start")
		}

		s.parkPanes("last")

		if !s.tooManyRunning() {
			t.Fatal("not refused at the cap")
		}

		s.RunSQL("SELECT order_id FROM orders LIMIT 100")

		if s.Results.Current() != nil {
			t.Error("a run started past the cap")
		}

		s.closeParked()
	})
}
