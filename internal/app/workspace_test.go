package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func openWorkspace(t *testing.T, dbPath, dir string) *Workspace {
	t.Helper()

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, QueriesDir: dir, InitialSQL: "SELECT 1", Delay: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}

	return w
}

func TestWorkspaceRestoresAfterCrash(t *testing.T) {
	tmp := t.TempDir()
	dbPath, dir := filepath.Join(tmp, "bqui.db"), filepath.Join(tmp, "queries")

	w := openWorkspace(t, dbPath, dir)
	if w.Tab().SQL != "SELECT 1" || w.Dirty() {
		t.Fatalf("new workspace = %+v dirty=%v", w.Tab(), w.Dirty())
	}

	w.Edited("SELECT 42 -- unsaved", 0, 9)
	w.SetSessionMode(true)

	// Autosave runs on its own after the debounce: no explicit Flush (the
	// app may be killed at any time).
	deadline := time.Now().Add(5 * time.Second)
	for n, _ := w.Saves(); n == 0; n, _ = w.Saves() {
		if time.Now().After(deadline) {
			t.Fatal("autosave never ran")
		}

		time.Sleep(5 * time.Millisecond)
	}

	w2 := openWorkspace(t, dbPath, dir)
	tab := w2.Tab()

	if tab.SQL != "SELECT 42 -- unsaved" || tab.CursorCol != 9 || !tab.SessionMode {
		t.Fatalf("restored = %+v", tab)
	}
}

func TestWorkspaceSaveOpenAndDirty(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "queries")
	w := openWorkspace(t, filepath.Join(tmp, "bqui.db"), dir)

	w.Edited("SELECT word FROM shakespeare", 0, 0)

	if err := w.Save(); !errors.Is(err, ErrNoFile) {
		t.Fatalf("save unlinked = %v", err)
	}

	path := filepath.Join(dir, "words.sql")
	if err := w.SaveAs(path, "", "p"); err != nil {
		t.Fatal(err)
	}

	if w.Dirty() || w.Tab().Title != "words" || w.Title() != "words" {
		t.Fatalf("after save as: dirty=%v title=%q", w.Dirty(), w.Title())
	}

	w.Edited("SELECT word, word_count FROM shakespeare", 0, 0)

	if !w.Dirty() || w.Title() != "words — Edited" {
		t.Fatalf("after edit: dirty=%v title=%q", w.Dirty(), w.Title())
	}

	if err := w.Save(); err != nil {
		t.Fatal(err)
	}

	q, body, err := store.ReadQuery(path)
	if err != nil || body != "SELECT word, word_count FROM shakespeare\n" || q.Project != "p" {
		t.Fatalf("file = %+v %q %v", q, body, err)
	}

	w.New()
	if w.Tab().File != "" || w.Dirty() {
		t.Fatalf("new = %+v", w.Tab())
	}

	sql, err := w.Open(path)
	if err != nil || sql != body || w.Dirty() {
		t.Fatalf("open = %q %v dirty=%v", sql, err, w.Dirty())
	}

	list, err := w.SavedQueries()
	if err != nil || len(list) != 1 || list[0].Title != "words" {
		t.Fatalf("saved = %+v %v", list, err)
	}

	// A linked file deleted behind our back: text survives, link drops.
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	_ = os.Remove(path)

	w2 := openWorkspace(t, filepath.Join(tmp, "bqui.db"), dir)
	if w2.Tab().File != "" || w2.Tab().SQL != body {
		t.Errorf("missing file restore = %+v", w2.Tab())
	}
}

func TestWorkspaceSessionsAndRunHistory(t *testing.T) {
	tmp := t.TempDir()
	w := openWorkspace(t, filepath.Join(tmp, "bqui.db"), tmp)
	rn, _ := newTestRunner(t)

	run := func(sql string) {
		req := bq.QueryRequest{SQL: sql}
		w.Prepare(&req)
		w.Finished(wait(t, rn.Start(req)), FakeProject, "")
	}

	run("SELECT 1 FROM orders")

	if on, id := w.SessionMode(); on || id != "" {
		t.Fatalf("session without mode = %v %q", on, id)
	}

	w.SetSessionMode(true)
	run("CREATE TEMP TABLE t AS SELECT 1")

	_, id := w.SessionMode()
	if id == "" {
		t.Fatal("session not captured")
	}

	req := bq.QueryRequest{SQL: "SELECT * FROM t"}
	w.Prepare(&req)

	if req.SessionID != id || req.CreateSession {
		t.Fatalf("joined request = %+v", req)
	}

	w.SetSessionMode(false)

	if _, id := w.SessionMode(); id != "" {
		t.Error("turning session mode off keeps the session")
	}

	deadline := time.Now().Add(5 * time.Second)

	for {
		runs, err := w.SearchRuns(context.Background(), "temp")
		if err != nil {
			t.Fatal(err)
		}

		if len(runs) == 1 && runs[0].SQL == "CREATE TEMP TABLE t AS SELECT 1" && runs[0].JobID != "" {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("runs = %+v", runs)
		}

		time.Sleep(5 * time.Millisecond)
	}
}

func TestJobRowsFromRunsAndFilter(t *testing.T) {
	rows := JobRowsFromRuns([]store.Run{
		{Project: "p", JobID: "j1", SQL: "SELECT word FROM shakespeare", State: "done"},
		{Project: "p", JobID: "j2", SQL: "SELEC 1", State: "failed", Error: "syntax"},
	})

	if rows[1].State != "error" || rows[0].User != LocalUser || rows[0].Ref.JobID != "j1" {
		t.Fatalf("rows = %+v", rows)
	}

	if got := FilterJobRows(rows, "WORD shakes"); len(got) != 1 || got[0].Ref.JobID != "j1" {
		t.Errorf("filter = %+v", got)
	}

	if got := FilterJobRows(rows, " "); len(got) != 2 {
		t.Errorf("empty filter = %d", len(got))
	}
}

func TestApplyPreferencesAndBytesLimit(t *testing.T) {
	p := store.Preferences{Location: "EU", DefaultDataset: "proj.ds"}

	req := bq.QueryRequest{SQL: "SELECT 1 FROM orders"}
	ApplyPreferences(p, &req)

	if req.Location != "EU" || req.MaxBytesBilled != 0 || req.DefaultDataset == nil || req.DefaultDataset.Dataset != "ds" {
		t.Fatalf("req = %+v", req)
	}

	keep := bq.QueryRequest{Location: "US", MaxBytesBilled: 5}
	ApplyPreferences(p, &keep)

	if keep.Location != "US" || keep.MaxBytesBilled != 5 {
		t.Errorf("explicit values overridden: %+v", keep)
	}

	// The byte limit comes from the query's configuration. The fake bills
	// 10 MiB: a 1 MiB limit fails like BigQuery does.
	cfg := bqconfig.DefaultLoadedConfig()
	cfg.MaxBytesBilled = 1 << 20

	if err := ApplyConfig(cfg, &req, ConfigScope{}); err != nil {
		t.Fatal(err)
	}

	rn, _ := newTestRunner(t)
	if s := wait(t, rn.Start(req)); s.State != RunFailed || !strings.Contains(s.Err.Error(), "exceeded limit for bytes billed") {
		t.Errorf("limited run = %v %v", s.State, s.Err)
	}
}

func TestWorkspaceLibrary(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	open := func() *Workspace {
		w, oerr := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 'sample'", Delay: time.Hour})
		if oerr != nil {
			t.Fatal(oerr)
		}

		return w
	}

	// First launch: the sample becomes workbook-<today>/Untitled-1.
	w := open()
	q, ok := w.CurrentQuery()

	if !ok || q.Name != "Untitled-1" || !strings.HasPrefix(q.Workbook, "workbook-") || strings.TrimSpace(w.Tab().SQL) != "SELECT 'sample'" || w.FileID() == "" {
		t.Fatalf("first query = %+v %v, tab %+v", q, ok, w.Tab())
	}

	if w.Title() != q.Workbook+" / Untitled-1" {
		t.Errorf("title = %q", w.Title())
	}

	// Edits autosave to the file on Flush (no explicit save).
	w.Edited("SELECT 42", 0, 0)

	if err = w.Flush(); err != nil {
		t.Fatal(err)
	}

	if _, body, _ := store.ReadQuery(q.Path); body != "SELECT 42\n" {
		t.Fatalf("autosaved body = %q", body)
	}

	// New query; switching back keeps edits made in the second one.
	q2, err := w.NewQuery(q.Workbook, "")
	if err != nil || q2.Name != "Untitled-2" || w.Tab().SQL != "" {
		t.Fatalf("new query = %+v %v", q2, err)
	}

	w.Edited("SELECT 2", 0, 0)

	if _, err = w.Switch(q.Path); err != nil || w.Tab().SQL != "SELECT 42\n" {
		t.Fatalf("switch back = %q %v", w.Tab().SQL, err)
	}

	if _, body, _ := store.ReadQuery(q2.Path); body != "SELECT 2\n" {
		t.Errorf("switching away did not save: %q", body)
	}

	// Runs attach to the file; renames keep the link (stable ID).
	id := w.FileID()
	w.Finished(RunSnapshot{Kind: "query", SQL: "SELECT 42", State: RunDone, Started: time.Now()}, "p", id)

	renamed, err := lib.MoveQuery(q, q.Workbook, "answer")
	if err != nil {
		t.Fatal(err)
	}

	w.Relink(q, renamed)

	if w.Tab().File != renamed.Path || !strings.HasSuffix(w.Title(), "/ answer") {
		t.Fatalf("relinked = %+v %q", w.Tab(), w.Title())
	}

	deadline := time.Now().Add(5 * time.Second)

	for {
		runs, _, _ := w.FileRuns(ctx, "")
		if len(runs) == 1 && runs[0].SQL == "SELECT 42" {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("file runs = %+v", runs)
		}

		time.Sleep(5 * time.Millisecond)
	}

	if _, err := w.Switch(q2.Path); err != nil {
		t.Fatal(err)
	}

	if runs, _, _ := w.FileRuns(ctx, ""); len(runs) != 0 {
		t.Errorf("other file has %d runs", len(runs))
	}

	// Relaunch restores the open query.
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	if w2 := open(); w2.Tab().File != q2.Path || w2.Tab().SQL != "SELECT 2\n" {
		t.Errorf("relaunch = %+v", w2.Tab())
	}
}

func TestFileRunsReportsTheCut(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	record := func(i int) {
		r := store.Run{Started: base.Add(time.Duration(i) * time.Second), Project: "p", SQL: "SELECT 1", State: "done", FileID: w.FileID()}
		if rerr := db.RecordRun(ctx, r); rerr != nil {
			t.Fatal(rerr)
		}
	}

	for i := range searchRunLimit {
		record(i)
	}

	// Control: exactly at the bound.
	if runs, more, ferr := w.FileRuns(ctx, ""); ferr != nil || len(runs) != searchRunLimit || more {
		t.Fatalf("at the bound: %d runs, more %v, %v", len(runs), more, ferr)
	}

	record(searchRunLimit)

	if runs, more, ferr := w.FileRuns(ctx, ""); ferr != nil || len(runs) != searchRunLimit || !more {
		t.Fatalf("over the bound: %d runs, more %v, %v", len(runs), more, ferr)
	}
}

func TestWorkspaceRecentRuns(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	id, now := w.FileID(), time.Now()
	script := &bigquery.Job{Statistics: &bigquery.JobStatistics{NumChildJobs: 3}}

	w.Finished(RunSnapshot{
		Kind: RunKindQuery, SQL: "SELECT 1; SELECT 2", State: RunDone, Started: now.Add(-time.Hour),
		Job: &bq.JobRef{Project: "p", Location: "US", JobID: "j_script"}, JobDetails: script,
	}, "p", id)
	w.Finished(RunSnapshot{
		Kind: RunKindQuery, SQL: "SELECT 1", State: RunDone, Started: now.Add(-time.Minute),
		Job: &bq.JobRef{Project: "p", Location: "US", JobID: "j_query"},
	}, "p", id)

	if err = db.RecordRun(ctx, store.Run{Started: now, Project: "p", JobID: "j_other", State: "done", FileID: "other"}); err != nil {
		t.Fatal(err)
	}

	var runs []store.Run

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) { // Finished records asynchronously
		if runs, _, err = w.RecentRuns(ctx, time.Now()); err == nil && len(runs) == 2 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("recent runs = %+v %v", runs, err)
		}
	}

	if runs[0].JobID != "j_query" || runs[0].Script || runs[1].JobID != "j_script" || !runs[1].Script {
		t.Errorf("recent runs = %+v", runs)
	}

	if err = w.OpenDraft(bq.JobRef{Project: "p", Location: "US", JobID: "j_draft"}, "", "SELECT 3", now); err != nil {
		t.Fatal(err)
	}

	if runs, _, err = w.RecentRuns(ctx, time.Now()); err != nil || len(runs) != 0 {
		t.Errorf("draft runs = %+v %v", runs, err)
	}

	nodb, err := OpenWorkspace(WorkspaceOptions{QueriesDir: t.TempDir(), InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if runs, _, err = nodb.RecentRuns(ctx, time.Now()); err != nil || len(runs) != 0 {
		t.Errorf("no database runs = %+v %v", runs, err)
	}
}

// TestWorkspaceFinishedAndDraftKeepTheirTab: a parked query's Finished
// updates only its own tab (no LastJob or aborted session carried into
// another), and Flush never saves an unedited draft as a tab.
func TestWorkspaceFinishedAndDraftKeepTheirTab(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(filepath.Join(dir, "libs"), "default")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lib.Close)

	w, err := OpenWorkspace(WorkspaceOptions{
		DB:      db,
		Library: lib,
		TabID:   "win-1",
		Delay:   time.Hour, // deterministic timer control
	})
	if err != nil {
		t.Fatal(err)
	}
	wb := w.Workbook()
	qAPath := w.Tab().File
	qAID := w.FileID()

	qB, err := w.NewQuery(wb, "SELECT 'query B'")
	if err != nil {
		t.Fatal(err)
	}

	// Start in Query A with SessionMode on; suppose Query A started in session "sess_aborted_1".
	if _, oerr := w.Open(qAPath); oerr != nil {
		t.Fatal(oerr)
	}
	w.SetSessionMode(true)

	// User switches to Query B, ends the old session, and turns SessionMode back on for a fresh session.
	if _, oerr := w.Open(qB.Path); oerr != nil {
		t.Fatal(oerr)
	}
	w.SetSessionMode(false) // ends session
	w.SetSessionMode(true)  // wants a fresh session (SessionID == "")

	// Parked Query A finishes in the background.
	w.Finished(RunSnapshot{
		ID:      10,
		Kind:    RunKindQuery,
		SQL:     "SELECT 'query A'",
		State:   RunDone,
		Started: time.Now(),
		Job:     &bq.JobRef{Project: "p", Location: "US", JobID: "job_from_A"},
		Result:  &bq.QueryResult{SessionID: "sess_aborted_1"},
	}, "p", qAID)

	if gotLast := w.Tab().LastJob; gotLast != "" {
		t.Errorf("Query B's Tab().LastJob overwritten by parked Query A's background completion: got %q, want \"\"", gotLast)
	}
	if _, gotSess := w.SessionMode(); gotSess == "sess_aborted_1" {
		t.Errorf("Workspace.Finished resurrected old/aborted SessionID %q into fresh session mode", gotSess)
	}

	// A brand-new Query C opens without another query's LastJob.
	qC, err := w.NewQuery(wb, "SELECT 'query C'")
	if err != nil {
		t.Fatal(err)
	}
	if gotLast := w.Tab().LastJob; gotLast != "" {
		t.Errorf("freshly created Query C (%s) inherited stale Tab().LastJob = %q", filepath.Base(qC.Path), gotLast)
	}

	// Part (b), black box: OpenDraft flushes outside w.mu before it installs
	// the draft, so a concurrent Finished (or EditedDoc) can set pending
	// during that flush. The next Flush must still not save the unedited
	// draft as a tab, which a relaunch would turn into a query file.
	persistedDraft := false
	nBefore := len(libraryFiles(t, lib))
	for attempt := range 30 {
		if _, oerr := w.Open(qC.Path); oerr != nil {
			t.Fatal(oerr)
		}
		w.Moved(attempt+1, 1) // ensures OpenDraft's pre-Flush performs a real SQLite write while unlocked

		stop := make(chan struct{})
		doneBg := make(chan struct{})
		go func() {
			defer close(doneBg)
			for {
				select {
				case <-stop:
					return
				default:
					w.SetSessionMode(true)
					runtime.Gosched()
				}
			}
		}()

		if derr := w.OpenDraft(bq.JobRef{Project: "p", Location: "US", JobID: "draft_99"}, wb, "SELECT 'unkept_draft_sql'", time.Now()); derr != nil {
			close(stop)
			<-doneBg
			t.Fatal(derr)
		}
		close(stop)
		<-doneBg

		// Quit flushes pending workspace state; the draft was never edited, saved or run.
		if ferr := w.Flush(); ferr != nil {
			t.Fatal(ferr)
		}

		tabs, terr := db.Tabs(context.Background())
		if terr == nil {
			for _, tb := range tabs {
				if tb.ID == "win-1" && strings.Contains(tb.SQL, "unkept_draft_sql") {
					persistedDraft = true
				}
			}
		}
		if persistedDraft {
			break
		}
	}

	wRelaunch, err := OpenWorkspace(WorkspaceOptions{
		DB:      db,
		Library: lib,
		TabID:   "win-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	nAfter := len(libraryFiles(t, lib))
	if persistedDraft || strings.Contains(wRelaunch.Tab().SQL, "unkept_draft_sql") || nAfter > nBefore {
		t.Errorf("OpenDraft/Flush race persisted unmaterialized draft to SQLite tabs; relaunch restored File=%q SQL=%q and query count grew %d -> %d",
			filepath.Base(wRelaunch.Tab().File), strings.TrimSpace(wRelaunch.Tab().SQL), nBefore, nAfter)
	}
}

// TestSiblingSnapshotsDrainOnQuit: snapshots a sibling window queued are
// written before FinishSnapshots on the primary workspace returns.
func TestSiblingSnapshotsDrainOnQuit(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}

	lib, err := store.OpenLibrary(filepath.Join(dir, "libs"), "default")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lib.Close)

	primary, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, TabID: "w-1"})
	if err != nil {
		t.Fatal(err)
	}
	sib, err := primary.Sibling("w-2", primary.Workbook())
	if err != nil {
		t.Fatal(err)
	}

	if primary.snaps == sib.snaps {
		t.Fatal("expected distinct snapshotWriters to test quit drain")
	}

	// Hold sib's snapshot writer briefly while primary.FinishSnapshots runs (as main_darwin.go WillTerminate does).
	unblock := make(chan struct{})
	origWrite := sib.snaps.write
	sib.snaps.write = func(j snapshotJob) error {
		<-unblock
		return origWrite(j)
	}

	sib.Edited("SELECT 'window 2 important snapshot'", 0, 0)
	if serr := sib.Save(); serr != nil {
		t.Fatal(serr)
	}
	if serr := sib.SnapshotSaved(); serr != nil {
		t.Fatal(serr)
	}

	// Quit calls only the primary's FinishSnapshots, then closes the database.
	done := make(chan struct{})
	go func() {
		time.Sleep(30 * time.Millisecond)
		close(unblock)
		close(done)
	}()

	primary.FinishSnapshots(time.Second) // returns immediately without waiting for sib!
	_ = db.Close()
	<-done

	// Reopen DB and check whether window 2's snapshot survived quit.
	db2, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	snaps, err := db2.Snapshots(context.Background(), sib.FileID(), 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) == 0 {
		t.Errorf("secondary window's queued snapshot was dropped on quit because primary.FinishSnapshots did not drain Sibling snapshotWriter before closeDB()")
	}
}
