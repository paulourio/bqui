package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// The window's edited dot clears after the autosave: the workspace calls
// back after each write of the open file, and only after a write that
// worked.
func TestWorkspaceOnWrite(t *testing.T) {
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

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, InitialSQL: "SELECT 1", Delay: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}

	var writes atomic.Int32

	w.SetOnWrite(func() {
		w.Unsaved() // takes the lock: the callback must run outside it
		writes.Add(1)
	})

	w.Edited("SELECT 2", 0, 0)

	if !w.Unsaved() {
		t.Fatal("an edit left the query saved")
	}

	waitFor(t, func() bool { return writes.Load() >= 1 }) // the autosave

	if w.Unsaved() || writes.Load() != 1 {
		t.Fatalf("after the autosave: unsaved %v, %d callbacks", w.Unsaved(), writes.Load())
	}

	if err := w.Save(); err != nil || writes.Load() != 2 {
		t.Fatalf("Save: %v, %d callbacks, want 2", err, writes.Load())
	}

	// A file that cannot be written: the dot stays and no callback runs.
	path := w.Tab().File
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 3", 0, 0)

	if err := w.Save(); err == nil {
		t.Fatal("Save over a folder worked")
	}

	time.Sleep(50 * time.Millisecond) // the autosave fails too

	if !w.Unsaved() || writes.Load() != 2 {
		t.Errorf("after failed writes: unsaved %v, %d callbacks, want 2", w.Unsaved(), writes.Load())
	}

	// Flush returns the file's error, and still writes the tab row, which
	// keeps the text for the next launch.
	n, _ := w.Saves()
	w.Edited("SELECT 4", 0, 0)

	if flushErr := w.Flush(); flushErr == nil || !strings.Contains(flushErr.Error(), filepath.Base(path)) {
		t.Errorf("Flush = %v, want the query file's error", flushErr)
	}

	if m, dbErr := w.Saves(); m <= n || dbErr != nil {
		t.Errorf("tab row: %d saves (before %d), error %v", m, n, dbErr)
	}
}
