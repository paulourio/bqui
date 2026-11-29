package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// snapshotList waits for queued snapshot writes and lists fileID's
// snapshots.
func snapshotList(t *testing.T, w *Workspace, fileID string) []store.Snapshot {
	t.Helper()

	if !w.WaitSnapshots(5 * time.Second) {
		t.Fatal("snapshot writes did not finish")
	}

	list, err := w.Snapshots(context.Background(), fileID)
	if err != nil {
		t.Fatal(err)
	}

	return list
}

func snapshotTexts(t *testing.T, w *Workspace, fileID string) []string {
	t.Helper()

	var out []string

	for _, s := range snapshotList(t, w, fileID) {
		text, err := w.SnapshotText(context.Background(), fileID, s.ID)
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, s.Source+":"+text)
	}

	return out
}

func TestSnapshotAfterSuccessfulEditorRun(t *testing.T) {
	const doc = "-- orders\nSELECT 1 FROM orders"

	w, _ := openLibraryWorkspace(t, t.TempDir())
	rn, _ := newTestRunner(t)
	id := w.FileID()

	w.Edited(doc, 0, 0)

	// The run's SQL is a statement of the document; the snapshot is the
	// whole document text.
	r := rn.Start(bq.QueryRequest{SQL: "SELECT 1 FROM orders"})
	w.NoteRunText(r.Snapshot().ID, id, doc)
	w.SnapshotRun(wait(t, r))

	if got := snapshotTexts(t, w, id); len(got) != 1 || got[0] != "run:"+doc {
		t.Fatalf("snapshots = %q", got)
	}

	if n := w.PendingRunNotes(); n != 0 {
		t.Fatalf("%d run notes left", n)
	}
}

func TestNoSnapshotFromOtherRuns(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, w *Workspace, rn *Runner, id string)
	}{
		{"failed run", func(t *testing.T, w *Workspace, rn *Runner, id string) {
			r := rn.Start(bq.QueryRequest{SQL: "SELEC broken"})
			w.NoteRunText(r.Snapshot().ID, id, "SELEC broken")
			w.SnapshotRun(wait(t, r))
		}},
		{"cancelled run", func(t *testing.T, w *Workspace, rn *Runner, id string) {
			r := rn.Start(bq.QueryRequest{SQL: "SELECT 1 FROM orders"})
			w.NoteRunText(r.Snapshot().ID, id, "SELECT 1 FROM orders")
			r.Cancel()

			s := wait(t, r)
			if s.State == RunDone {
				t.Skip("the fake finished before the cancel")
			}

			w.SnapshotRun(s)
		}},
		{"run without a note", func(t *testing.T, w *Workspace, rn *Runner, _ string) {
			w.SnapshotRun(wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT 1 FROM orders"})))
		}},
		{"job document", func(t *testing.T, w *Workspace, rn *Runner, _ string) {
			r := rn.Start(bq.QueryRequest{SQL: "SELECT 1 FROM orders"})
			w.NoteRunText(r.Snapshot().ID, "job:x", "SELECT 1 FROM orders")
			w.SnapshotRun(wait(t, r))

			if got := snapshotList(t, w, "job:x"); len(got) != 0 {
				t.Fatalf("%d snapshots under %s", len(got), "job:x")
			}
		}},
		{"stale file", func(t *testing.T, w *Workspace, rn *Runner, _ string) {
			r := rn.Start(bq.QueryRequest{SQL: "SELECT 1 FROM orders"})
			w.NoteRunText(r.Snapshot().ID, "another-file", "SELECT 1 FROM orders")
			w.SnapshotRun(wait(t, r))

			if got := snapshotList(t, w, "another-file"); len(got) != 0 {
				t.Fatalf("%d snapshots under %s", len(got), "another-file")
			}
		}},
		{"preview", func(t *testing.T, w *Workspace, rn *Runner, id string) {
			r := rn.Preview(bq.TableRef{Project: "bigquery-public-data", Dataset: "samples", Table: "shakespeare"})
			w.NoteRunText(r.Snapshot().ID, id, "SELECT 1 FROM orders")
			w.SnapshotRun(wait(t, r))
		}},
		{"control: successful run", func(t *testing.T, w *Workspace, rn *Runner, id string) {
			r := rn.Start(bq.QueryRequest{SQL: "SELECT 1 FROM orders"})
			w.NoteRunText(r.Snapshot().ID, id, "SELECT 1 FROM orders")
			w.SnapshotRun(wait(t, r))
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, _ := openLibraryWorkspace(t, t.TempDir())
			rn, _ := newTestRunner(t)
			id := w.FileID()

			c.run(t, w, rn, id)

			want := 0
			if strings.HasPrefix(c.name, "control") {
				want = 1
			}

			if got := snapshotList(t, w, id); len(got) != want {
				t.Fatalf("%d snapshots, want %d", len(got), want)
			}

			if n := w.PendingRunNotes(); n != 0 {
				t.Fatalf("%d run notes left", n)
			}
		})
	}
}

func TestRunNotesAreBounded(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	id := w.FileID()

	for i := range maxRunNotes {
		w.NoteRunText(i, id, "SELECT 1")
	}

	if n := w.PendingRunNotes(); n != maxRunNotes {
		t.Fatalf("control at the bound: %d notes", n)
	}

	w.NoteRunText(maxRunNotes, id, "SELECT 1")

	if n := w.PendingRunNotes(); n != maxRunNotes {
		t.Fatalf("over the bound: %d notes", n)
	}

	w.mu.Lock()
	_, oldest := w.runNotes[0]
	w.mu.Unlock()

	if oldest {
		t.Fatal("the oldest note was kept")
	}
}

func TestSnapshotOnExplicitSaveOnly(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	id := w.FileID()

	// Autosave and switching save the file but take no snapshot.
	w.Edited("SELECT 'autosaved'", 0, 0)

	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	if got := snapshotList(t, w, id); len(got) != 0 {
		t.Fatalf("autosave took %d snapshots", len(got))
	}

	w.Edited("SELECT 'saved'", 0, 0)

	if err := w.Save(); err != nil {
		t.Fatal(err)
	}

	if err := w.SnapshotSaved(); err != nil {
		t.Fatal(err)
	}

	if err := w.SnapshotSaved(); err != nil { // same text again
		t.Fatal(err)
	}

	if got := snapshotTexts(t, w, id); len(got) != 1 || got[0] != "save:SELECT 'saved'" {
		t.Fatalf("snapshots = %q", got)
	}

	q, err := w.Library().CreateQuery(mustQuery(t, w).Workbook, "SELECT 'other'")
	if err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 'switched'", 0, 0)

	if _, err := w.Switch(q.Path); err != nil {
		t.Fatal(err)
	}

	if got := snapshotList(t, w, id); len(got) != 1 {
		t.Fatalf("switching took a snapshot: %d", len(got))
	}
}

func mustQuery(t *testing.T, w *Workspace) store.Query {
	t.Helper()

	q, ok := w.CurrentQuery()
	if !ok {
		t.Fatal("no library query open")
	}

	return q
}

func TestSnapshotSizeBound(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	id := w.FileID()

	w.Edited(strings.Repeat("x", store.MaxSnapshotBytes+1), 0, 0)

	if err := w.SnapshotSaved(); !errors.Is(err, store.ErrSnapshotTooLarge) {
		t.Fatalf("over the bound: %v", err)
	}

	w.Edited(strings.Repeat("x", store.MaxSnapshotBytes), 0, 0)

	if err := w.SnapshotSaved(); err != nil {
		t.Fatalf("at the bound: %v", err)
	}

	if got := snapshotList(t, w, id); len(got) != 1 || got[0].Bytes != store.MaxSnapshotBytes {
		t.Fatalf("snapshots = %+v", got)
	}
}

func TestSnapshotBacklog(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	id := w.FileID()

	release := make(chan struct{})
	add := w.snaps.write
	w.snaps.write = func(j snapshotJob) error {
		<-release

		return add(j)
	}

	// Alternate the sources so no job supersedes the one queued before it.
	source := func(i int) string { return []string{store.SnapshotSave, store.SnapshotRun}[i%2] }

	for i := range maxPendingSnapshots {
		if err := w.snaps.enqueue(id, source(i), "SELECT "+strings.Repeat("1", i+1)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}

	if err := w.snaps.enqueue(id, source(maxPendingSnapshots), "SELECT 'one too many'"); !errors.Is(err, ErrSnapshotBacklog) {
		t.Fatalf("over the backlog: %v", err)
	}

	if w.WaitSnapshots(10 * time.Millisecond) {
		t.Fatal("WaitSnapshots returned true while writes were held")
	}

	close(release)

	if got := snapshotList(t, w, id); len(got) != maxPendingSnapshots {
		t.Fatalf("%d snapshots, want %d", len(got), maxPendingSnapshots)
	}
}

// TestRepeatedSavesDoNotReportBacklog presses Save many times while the
// writer is held: each save supersedes the queued one, so none reports a
// backlog, and the newest text is kept. Without superseding, the fourth
// save past the one in flight fails with ErrSnapshotBacklog.
func TestRepeatedSavesDoNotReportBacklog(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	id := w.FileID()

	release, started := make(chan struct{}), make(chan struct{}, 1)
	add := w.snaps.write
	w.snaps.write = func(j snapshotJob) error {
		select {
		case started <- struct{}{}:
		default:
		}

		<-release

		return add(j)
	}

	for i := range 3 * maxPendingSnapshots {
		w.Edited("SELECT "+strconv.Itoa(i), 0, 0)

		if err := w.SnapshotSaved(); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}

		if i == 0 {
			<-started // the first save is being written; the rest queue
		}
	}

	close(release)

	want := []string{"save:SELECT " + strconv.Itoa(3*maxPendingSnapshots-1), "save:SELECT 0"}
	if got := snapshotTexts(t, w, id); !slices.Equal(got, want) {
		t.Fatalf("snapshots = %q, want %q", got, want)
	}
}

// TestRunSnapshotIsTheStartText edits the document while the run goes:
// the snapshot is the text the run started from, not the text at finish.
func TestRunSnapshotIsTheStartText(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	rn, _ := newTestRunner(t)
	id := w.FileID()

	const start, later = "-- start\nSELECT 1 FROM orders", "-- edited during the run"

	w.Edited(start, 0, 0)

	r := rn.Start(bq.QueryRequest{SQL: "SELECT 1 FROM orders"})
	w.NoteRunText(r.Snapshot().ID, id, start)
	w.Edited(later, 0, 0)
	w.SnapshotRun(wait(t, r))

	if got := snapshotTexts(t, w, id); len(got) != 1 || got[0] != "run:"+start {
		t.Fatalf("snapshots = %q, want the start text", got)
	}
}

// TestFinishSnapshotsWarnsOfDroppedWrites quits with writes held: the
// warning names how many are dropped.
func TestFinishSnapshotsWarnsOfDroppedWrites(t *testing.T) {
	var logs bytes.Buffer

	dir := t.TempDir()

	db, err := store.Open(filepath.Join(dir, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(filepath.Join(dir, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	w, err := OpenWorkspace(WorkspaceOptions{
		DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	w.FinishSnapshots(time.Millisecond) // control: nothing pending, no warning

	if strings.Contains(logs.String(), "pending at quit") {
		t.Fatalf("warned with nothing pending: %s", logs.String())
	}

	release := make(chan struct{})
	defer close(release)

	add := w.snaps.write
	w.snaps.write = func(j snapshotJob) error {
		<-release

		return add(j)
	}

	_ = w.snaps.enqueue(w.FileID(), store.SnapshotSave, "SELECT 'a'")
	_ = w.snaps.enqueue(w.FileID(), store.SnapshotRun, "SELECT 'b'")

	w.FinishSnapshots(10 * time.Millisecond)

	if out := logs.String(); !strings.Contains(out, "pending at quit") || !strings.Contains(out, "pending=2") {
		t.Fatalf("log = %s", out)
	}
}

func TestSnapshotsFollowMoveNotDuplicate(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	id := w.FileID()
	lib := w.Library()

	w.Edited("SELECT 'kept'", 0, 0)

	if err := w.Save(); err != nil {
		t.Fatal(err)
	}

	if err := w.SnapshotSaved(); err != nil {
		t.Fatal(err)
	}

	q := mustQuery(t, w)

	wb, err := lib.CreateWorkbook("other", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	moved, err := lib.MoveQuery(q, wb.Name, "renamed")
	if err != nil {
		t.Fatal(err)
	}

	w.Relink(q, moved)

	dup, err := lib.DuplicateQuery(moved)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Switch(dup.Path); err != nil {
		t.Fatal(err)
	}

	if got := snapshotList(t, w, w.FileID()); len(got) != 0 || w.FileID() == id {
		t.Fatalf("duplicate: id %q, %d snapshots", w.FileID(), len(got))
	}

	if _, err := w.Switch(moved.Path); err != nil {
		t.Fatal(err)
	}

	if w.FileID() != id {
		t.Fatalf("moved query has ID %q, want %q", w.FileID(), id)
	}

	if got := snapshotTexts(t, w, id); len(got) != 1 || got[0] != "save:SELECT 'kept'" {
		t.Fatalf("after move: %q", got)
	}
}

func TestSnapshotKeepSetting(t *testing.T) {
	cases := []struct {
		name     string
		ui       map[string]any
		want     int
		warnings int
	}{
		{"missing", nil, 20, 0},
		{"zero", map[string]any{"snapshots": map[string]any{"keep": int64(0)}}, 0, 0},
		{"max", map[string]any{"snapshots": map[string]any{"keep": int64(100)}}, 100, 0},
		{"negative", map[string]any{"snapshots": map[string]any{"keep": int64(-1)}}, 20, 1},
		{"over", map[string]any{"snapshots": map[string]any{"keep": int64(101)}}, 20, 1},
		{"string", map[string]any{"snapshots": map[string]any{"keep": "20"}}, 20, 1},
		{"float", map[string]any{"snapshots": map[string]any{"keep": 2.5}}, 20, 1},
		{"unknown key", map[string]any{"snapshots": map[string]any{"kept": int64(3)}}, 20, 1},
	}

	for _, c := range cases {
		keep, warnings := SnapshotKeep(c.ui)
		if keep != c.want || len(warnings) != c.warnings {
			t.Errorf("%s: keep %d, warnings %q", c.name, keep, warnings)
		}

		for _, w := range warnings {
			if !strings.HasPrefix(w, "[ui.snapshots] ") {
				t.Errorf("%s: warning %q does not name the table", c.name, w)
			}
		}
	}
}

func TestSnapshotKeepZeroTakesNone(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	id := w.FileID()

	w.SetSnapshotKeep(0)
	w.Edited("SELECT 'none'", 0, 0)

	if err := w.SnapshotSaved(); err != nil {
		t.Fatal(err)
	}

	w.SetSnapshotKeep(store.DefaultSnapshotKeep) // the listing shows what was kept

	if got := snapshotList(t, w, id); len(got) != 0 {
		t.Fatalf("keep 0 took %d snapshots", len(got))
	}
}
