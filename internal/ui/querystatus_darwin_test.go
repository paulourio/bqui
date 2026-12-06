//go:build darwin

package ui

import (
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// statusShell is a library Shell whose App keeps query statuses, with
// every query held running until hold closes.
func statusShell(t *testing.T) (*Shell, store.Query, chan struct{}) {
	t.Helper()

	s, _, qs := newLibraryShell(t, "SELECT 1", "SELECT 2")
	hold := make(chan struct{})

	onMain(t, func() {
		s.opts.Queries.(*app.FakeBackend).QueryHold = hold
		s.App.queryStatus = app.NewQueryStatus()
		s.windows = []*Shell{s}
	})

	return s, qs[0], hold
}

func statusOf(t *testing.T, s *Shell, path string) app.QueryState {
	t.Helper()

	var st app.QueryState

	onMain(t, func() { st, _ = s.queryStatus().State(path) })

	return st
}

// A query renamed while it runs ends on its new name; the old one shows
// nothing.
func TestQueryStatusRenamedWhileRunning(t *testing.T) {
	s, q, hold := statusShell(t)

	var run *app.Run

	onMain(t, func() {
		s.RunSQL("SELECT 1")
		run = s.Results.Current()
		s.MoveQuery(q, q.Workbook, "renamed")
	})

	moved := filepath.Join(filepath.Dir(q.Path), "renamed.sql")
	if st := statusOf(t, s, moved); st != app.QueryRunning {
		t.Fatalf("after the rename: %v", st)
	}

	close(hold)
	<-run.Done()
	waitMain(t, "the run's end", func() bool { st, _ := s.queryStatus().State(moved); return st != app.QueryRunning })

	if st := statusOf(t, s, q.Path); st != app.QueryIdle {
		t.Errorf("old path: %v", st)
	}
}

// A workbook renamed while one of its queries runs: the run ends on the
// query's path in the renamed workbook.
func TestQueryStatusWorkbookRenamed(t *testing.T) {
	s, q, hold := statusShell(t)

	var run *app.Run

	onMain(t, func() {
		s.RunSQL("SELECT 1")
		run = s.Results.Current()
		for _, wb := range s.Workspace.Library().MustWorkbooks() {
			if wb.Name == q.Workbook {
				s.RenameWorkbookTo(wb, "wb2")
			}
		}
	})

	moved := filepath.Join(filepath.Dir(filepath.Dir(q.Path)), "wb2", filepath.Base(q.Path))
	if st := statusOf(t, s, moved); st != app.QueryRunning {
		t.Fatalf("after the workbook rename: %v", st)
	}

	close(hold)
	<-run.Done()
	waitMain(t, "the run's end", func() bool { st, _ := s.queryStatus().State(moved); return st != app.QueryRunning })
}

// Closing a window that runs a query ends its status: the query shows
// cancelled, not running, in the other windows.
func TestQueryStatusWindowClosed(t *testing.T) {
	s, q, hold := statusShell(t)

	defer close(hold)

	onMain(t, func() {
		s.RunSQL("SELECT 1")
		s.Close()
	})

	if st := statusOf(t, s, q.Path); st != app.QueryCancelled {
		t.Errorf("after Close: %v, want cancelled", st)
	}
}
