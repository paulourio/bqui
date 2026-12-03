package app

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// TestWorkspaceOpenReadOnlyFile opens a query with no ID in a folder the
// app cannot write: the ID cannot be saved, which is logged, and the
// document still gets a key (the editor tags its reports with it).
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

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	var log bytes.Buffer

	w, err := OpenWorkspace(WorkspaceOptions{
		DB: db, QueriesDir: filepath.Join(tmp, "queries"), InitialSQL: "SELECT 1", Delay: 10 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(&log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Open(path); err != nil {
		t.Fatal(err)
	}

	if w.DocKey() == "" {
		t.Error("a read-only query opened with an empty document key")
	}

	if !strings.Contains(log.String(), "saving the query's ID failed") {
		t.Errorf("the failed ID write was not logged; log: %q", log.String())
	}
}
