package app

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// openLoggedWorkspace opens a workspace in tmp whose log goes to log.
func openLoggedWorkspace(t *testing.T, tmp string, log *bytes.Buffer) *Workspace {
	t.Helper()

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := OpenWorkspace(WorkspaceOptions{
		DB: db, QueriesDir: filepath.Join(tmp, "queries"), InitialSQL: "SELECT 1", Delay: 10 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	return w
}

// TestWorkspaceOpenReadOnlyFile opens a query with no ID in a folder the
// app cannot write: the ID cannot be saved, and that is logged.
// (store.EnsureID returns the new ID with the write error, so the file
// still gets an ID for this session; TestWorkspaceOpenNoID covers the
// case where none comes back.)
func TestWorkspaceOpenReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes read-only folders")
	}

	tmp := t.TempDir()
	ro := filepath.Join(tmp, "ro")
	path := filepath.Join(ro, "q.sql")

	if err := os.MkdirAll(ro, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("SELECT 1\n"), 0o444); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })

	var log bytes.Buffer

	w := openLoggedWorkspace(t, tmp, &log)
	if _, err := w.Open(path); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(log.String(), "saving the query's ID failed") {
		t.Errorf("the failed ID write was not logged; log: %q", log.String())
	}
}

// TestWorkspaceOpenNoID: when giving the file an ID returns none (its
// re-read failed), the query still gets an ID for this session, which
// keys its run history and the editor's reports.
func TestWorkspaceOpenNoID(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "q.sql")

	if err := os.WriteFile(path, []byte("SELECT 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	saved := ensureID
	ensureID = func(string) (string, error) { return "", errors.New("re-read failed") }

	t.Cleanup(func() { ensureID = saved })

	var log bytes.Buffer

	w := openLoggedWorkspace(t, tmp, &log)
	if _, err := w.Open(path); err != nil {
		t.Fatal(err)
	}

	w.mu.Lock()
	id := w.fileID
	w.mu.Unlock()

	if id == "" {
		t.Error("a query whose ID could not be made has no ID")
	}

	if !strings.Contains(log.String(), "re-read failed") {
		t.Errorf("the failure was not logged; log: %q", log.String())
	}
}
