//go:build darwin

package ui

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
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

// A run request whose statement resolved after the window switched to an
// Open Job draft or another query is dropped: the draft is not created and
// nothing runs against the new document.
func TestStaleRunRequestAfterDocumentSwitchIsDropped(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 'from_query_a'", "SELECT 'from_query_b'")
	defer onMain(t, s.Close)

	var (
		draftPath string
		setupErr  error
	)
	onMain(t, func() {
		docA := s.Workspace.DocKey()

		// User switches to an Open Job draft while Run Statement at Cursor for docA was resolving.
		if err := s.Workspace.OpenDraft(
			bq.JobRef{Project: "p", Location: "US", JobID: "job_123"},
			"SELECT 'untouched_draft'",
			"wb",
			time.Now(),
		); err != nil {
			setupErr = err

			return
		}
		d, ok := s.Workspace.Draft()
		if !ok {
			t.Error("expected active draft")

			return
		}
		draftPath = d.Path
		s.showDocument()

		// Late callback from Editor.OnRun arrives carrying req.Doc == docA != Workspace.DocKey().
		s.runFromEditor(RunRequest{
			Doc:    docA,
			SQL:    "SELECT 'from_query_a'",
			Text:   "SELECT 'from_query_a'",
			Origin: app.RunOrigin{},
			Placed: true,
		})

		if s.Results.Current() != nil || s.editorRun != nil {
			t.Errorf("expected stale runFromEditor to be dropped, got current=%v editorRun=%v",
				s.Results.Current(), s.editorRun)
		}
	})
	if setupErr != nil {
		t.Fatal(setupErr)
	}

	if _, err := os.Stat(draftPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected untouched draft %s not to be materialized on disk, stat err=%v", draftPath, err)
	}
}

// recordingQueryBackend wraps FakeBackend to record the last QueryRequest.
type recordingQueryBackend struct {
	*app.FakeBackend
	mu  sync.Mutex
	req bq.QueryRequest
}

func (r *recordingQueryBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	r.mu.Lock()
	r.req = req
	r.mu.Unlock()

	return r.FakeBackend.Query(ctx, req)
}

func (r *recordingQueryBackend) lastReq() bq.QueryRequest {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.req
}

// RunFileSQL for a file that is not open runs with that file's ID, not
// the open document's, and does not join the open document's session.
func TestRunFileSQLUsesTargetFileIDAndSkipsOpenSession(t *testing.T) {
	rec := &recordingQueryBackend{FakeBackend: &app.FakeBackend{}}
	s, lib, _ := newLibraryShellWith(t, func(o *Options) {
		o.Backend = rec
		o.Queries = rec
		o.Jobs = rec
	}, "SELECT 1")
	defer onMain(t, s.Close)

	q2, err := lib.CreateNamedQueryID("wb", "Target", "p1-10-target-id", "SELECT 2")
	if err != nil {
		t.Fatal(err)
	}

	id2, err := store.QueryID(q2.Path)
	if err != nil || id2 != "p1-10-target-id" {
		t.Fatalf("QueryID(%s) = (%q, %v)", q2.Path, id2, err)
	}

	var run *app.Run
	onMain(t, func() {
		if id1 := s.Workspace.FileID(); id1 == "" || id1 == id2 {
			t.Errorf("expected distinct open fileID (%q) and target fileID (%q)", id1, id2)

			return
		}

		s.Workspace.SetSessionMode(true)
		s.RunFileSQL("SELECT 2", q2.Path)
		run = s.Results.Current()
		if run == nil {
			t.Error("RunFileSQL started no run")

			return
		}

		runID := run.Snapshot().ID
		if got := s.resultsFileOf(runID); got != id2 {
			t.Errorf("resultsFileOf(%d) = %q, want %q", runID, got, id2)
		}
		if got := s.runFiles[runID]; got != id2 {
			t.Errorf("runFiles[%d] = %q, want %q", runID, got, id2)
		}
	})
	if run == nil {
		return
	}

	waitDone(t, run)

	gotReq := rec.lastReq()
	if gotReq.CreateSession || gotReq.SessionID != "" {
		t.Fatalf("expected RunFileSQL on unopened file to skip Workspace.Prepare, got CreateSession=%v SessionID=%q",
			gotReq.CreateSession, gotReq.SessionID)
	}
}
