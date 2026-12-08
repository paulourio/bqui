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

// TestWorkspaceOpenReadOnlyFile opens a plain .sql query (with no header) in a
// read-only folder: the file is never rewritten on disk, logs no warning, and
// gets a stable SQLite identity that persists across workspace reopens.
func TestWorkspaceOpenReadOnlyFile(t *testing.T) {
	tmp := t.TempDir()
	ro := filepath.Join(tmp, "ro")
	path := filepath.Join(ro, "q.sql")

	if err := os.MkdirAll(ro, 0o755); err != nil {
		t.Fatal(err)
	}

	orig := []byte("SELECT 1\n")
	if err := os.WriteFile(path, orig, 0o444); err != nil {
		t.Fatal(err)
	}

	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if err = os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })

	var log bytes.Buffer

	w := openLoggedWorkspace(t, tmp, &log)
	if _, err = w.Open(path); err != nil {
		t.Fatal(err)
	}

	if log.Len() != 0 {
		t.Errorf("unexpected warning opening read-only plain .sql: %q", log.String())
	}

	id1 := w.FileID()
	if id1 == "" {
		t.Fatal("opened plain .sql file has empty FileID")
	}

	afterBytes, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(afterBytes, orig) {
		t.Fatalf("plain .sql bytes changed on open: got %q, err %v", afterBytes, err)
	}

	afterInfo, err := os.Stat(path)
	if err != nil || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Errorf("plain .sql mtime changed on open: %v -> %v", beforeInfo.ModTime(), afterInfo.ModTime())
	}

	// Reopening in a new Workspace over the same DB restores the same stable ID.
	w2, err := OpenWorkspace(WorkspaceOptions{
		DB: w.DB(), QueriesDir: filepath.Join(tmp, "queries"), InitialSQL: "SELECT 1", Delay: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = w2.Open(path); err != nil {
		t.Fatal(err)
	}

	if id2 := w2.FileID(); id2 != id1 {
		t.Errorf("FileID across workspace reopen = %q, want %q", id2, id1)
	}
}

// TestWorkspaceOpenNoID: when recording the file's local identity fails, the
// query still gets an in-memory ID for this session, which keys its run history
// and the editor's reports, and the failure is logged.
func TestWorkspaceOpenNoID(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "q.sql")

	if err := os.WriteFile(path, []byte("SELECT 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	saved := resolveIdentity
	resolveIdentity = func(*store.DB, string) (string, error) { return "", errors.New("db identity failed") }

	t.Cleanup(func() { resolveIdentity = saved })

	var log bytes.Buffer

	w := openLoggedWorkspace(t, tmp, &log)
	if _, err := w.Open(path); err != nil {
		t.Fatal(err)
	}

	if id := w.FileID(); id == "" {
		t.Error("a query whose ID could not be recorded has no session ID")
	}

	if !strings.Contains(log.String(), "db identity failed") {
		t.Errorf("the failure was not logged; log: %q", log.String())
	}
}
