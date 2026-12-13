package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func sessionWorkspace(t *testing.T) (*store.DB, *store.Library, store.Query, store.Query) {
	t.Helper()

	dir := t.TempDir()

	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(dir, "lib")
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	q1, err := lib.CreateNamedQuery(wb.Name, "q1", "CREATE TEMP TABLE t AS SELECT 1")
	if err != nil {
		t.Fatal(err)
	}

	q2, err := lib.CreateNamedQuery(wb.Name, "q2", "SELECT x FROM t")
	if err != nil {
		t.Fatal(err)
	}

	return db, lib, q1, q2
}

func sessionRun(sql, session string, started time.Time) RunSnapshot {
	return RunSnapshot{
		Kind: RunKindQuery, State: RunDone, Started: started, SQL: sql, CreatedSession: true,
		Job:    &bq.JobRef{Project: "p", Location: "US", JobID: "j"},
		Result: &bq.QueryResult{SessionID: session},
	}
}

// The session a run created belongs to the window: switching queries
// while it runs keeps its ID for the next run. The control: a run that
// started before session mode was turned off and on again names a
// session the window has left.
func TestSessionSurvivesQuerySwitch(t *testing.T) {
	db, lib, q1, q2 := sessionWorkspace(t)

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Open(q1.Path); err != nil {
		t.Fatal(err)
	}

	w.SetSessionMode(true)

	started, file1 := time.Now(), w.FileID()

	if _, err := w.Open(q2.Path); err != nil {
		t.Fatal(err)
	}

	w.Finished(sessionRun(q1.Name, "sess-abc", started), "p", file1)

	var req bq.QueryRequest
	if w.Prepare(&req); req.SessionID != "sess-abc" || req.CreateSession {
		t.Fatalf("after a switch mid-run: SessionID %q, CreateSession %v; want sess-abc", req.SessionID, req.CreateSession)
	}

	stale := time.Now()

	w.SetSessionMode(false)
	w.SetSessionMode(true)
	w.Finished(sessionRun(q2.Name, "sess-old", stale.Add(-time.Second)), "p", w.FileID())

	if on, id := w.SessionMode(); !on || id != "" {
		t.Fatalf("a run from before the reset named the session: on %v, id %q", on, id)
	}
}

// A launch that restores only part of its state (a safe launch after a
// crash, Shift or --reset-state) starts outside the session the window
// last used; a full restore rejoins it (the control).
func TestPartialRestoreForgetsSession(t *testing.T) {
	db, lib, q1, _ := sessionWorkspace(t)

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Open(q1.Path); err != nil {
		t.Fatal(err)
	}

	w.SetSessionMode(true)
	w.Finished(sessionRun(q1.Name, "sess-saved", time.Now()), "p", w.FileID())

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		forget bool
		wantOn bool
		wantID string
	}{
		{"full restore", false, true, "sess-saved"},
		{"reset", true, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour, ForgetSession: tc.forget})
			if err != nil {
				t.Fatal(err)
			}

			if on, id := r.SessionMode(); on != tc.wantOn || id != tc.wantID {
				t.Fatalf("restored session: on %v, id %q; want %v, %q", on, id, tc.wantOn, tc.wantID)
			}
		})
	}
}

// Only a full restore rejoins sessions: --reset-state and Shift
// (RestoreNone) and a launch after one that never finished starting
// (RestoreSafe) do not.
func TestStateRestoresSession(t *testing.T) {
	db, _, _, _ := sessionWorkspace(t)

	var nilState *State
	if !nilState.RestoresSession() {
		t.Error("a nil State does not restore the session")
	}

	first, err := OpenState(StateOptions{DB: db})
	if err != nil {
		t.Fatal(err)
	}

	if first.Mode() != RestoreAll || !first.RestoresSession() {
		t.Errorf("a normal launch: mode %v, restores session %v", first.Mode(), first.RestoresSession())
	}

	first.Close()

	safe, err := OpenState(StateOptions{DB: db}) // the first never called Started
	if err != nil {
		t.Fatal(err)
	}

	if safe.Mode() != RestoreSafe || safe.RestoresSession() {
		t.Errorf("a safe launch: mode %v, restores session %v", safe.Mode(), safe.RestoresSession())
	}

	safe.Close()

	reset, err := OpenState(StateOptions{DB: db, Skip: true})
	if err != nil {
		t.Fatal(err)
	}

	if reset.Mode() != RestoreNone || reset.RestoresSession() {
		t.Errorf("a reset launch: mode %v, restores session %v", reset.Mode(), reset.RestoresSession())
	}

	reset.Close()
}

// Only the launch's own restore forgets sessions: a window opened later
// from a workspace restored with ForgetSession (New Window, Sibling)
// keeps the session its tab row names. The control: the launch's
// workspace itself starts outside its session.
func TestSiblingKeepsSession(t *testing.T) {
	db, lib, q1, _ := sessionWorkspace(t)

	for _, tab := range []string{"w1", "w2"} {
		w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour, TabID: tab})
		if err != nil {
			t.Fatal(err)
		}

		if _, err := w.Open(q1.Path); err != nil {
			t.Fatal(err)
		}

		w.SetSessionMode(true)
		w.Finished(sessionRun(q1.Name, "sess-"+tab, time.Now()), "p", w.FileID())

		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
	}

	launch, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour, TabID: "w1", ForgetSession: true})
	if err != nil {
		t.Fatal(err)
	}

	if on, id := launch.SessionMode(); on || id != "" {
		t.Fatalf("the launch's window: on %v, id %q; want no session", on, id)
	}

	later, err := launch.Sibling("w2", "")
	if err != nil {
		t.Fatal(err)
	}

	if on, id := later.SessionMode(); !on || id != "sess-w2" {
		t.Fatalf("a window opened later: on %v, id %q; want its session sess-w2", on, id)
	}
}
