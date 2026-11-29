//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// newSnapshotShell builds a Shell over the fake backend with a database
// and a library, so editor runs can take snapshots.
func newSnapshotShell(t *testing.T) *Shell {
	t.Helper()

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

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          fake,
			Workspace:     w,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	return s
}

// TestEditorRunsTakeSnapshotsAndForgetNotes runs the open query from the
// editor several times, failing once: every finished run drops its note,
// and only the successful runs keep a snapshot of the document text. A
// run requested in another document takes none. Without the SnapshotRun
// call in recordFinished the notes stay; keying the note by the document
// open at delivery (not the request's) stores the other query's text.
func TestEditorRunsTakeSnapshotsAndForgetNotes(t *testing.T) {
	s := newSnapshotShell(t)
	fileID := s.Workspace.FileID()

	runs := []struct{ doc, text string }{
		{fileID, "-- one\nSELECT order_id FROM orders LIMIT 5"},
		{fileID, "SELEC broken"},
		{fileID, "-- two\nSELECT order_id FROM orders LIMIT 6"},
		// Requested in another query, delivered after this one opened (a
		// statement at the cursor resolved late): no snapshot here.
		{"other-query-id", "-- other\nSELECT order_id FROM orders LIMIT 7"},
	}

	for _, run := range runs {
		var r *app.Run

		text := run.text

		onMain(t, func() {
			s.runFromEditor(RunRequest{Doc: run.doc, SQL: text, Text: text})
			r = s.Results.Current()
		})

		if r == nil {
			t.Fatalf("no run for %q", text)
		}

		waitDone(t, r)
	}

	if n := s.Workspace.PendingRunNotes(); n != 0 {
		t.Fatalf("%d run notes kept after every run finished", n)
	}

	if !s.Workspace.WaitSnapshots(5 * time.Second) {
		t.Fatal("snapshot writes did not finish")
	}

	list, err := s.Workspace.Snapshots(context.Background(), fileID)
	if err != nil {
		t.Fatal(err)
	}

	if len(list) != 2 || list[0].Preview != "-- two" || list[1].Preview != "-- one" || list[0].Source != store.SnapshotRun {
		t.Fatalf("snapshots = %+v", list)
	}
}
