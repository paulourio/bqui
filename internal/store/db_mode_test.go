//go:build unix

package store

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// withUmask022 runs the test under the common default umask, which would
// leave a file created with 0666 readable by everyone.
func withUmask022(t *testing.T) {
	t.Helper()

	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s: mode %#o, want %#o", filepath.Base(path), got, want)
	}
}

// writeAndCheck makes one write so SQLite creates the -wal and -shm files,
// then checks that every database file present is private to the owner.
func writeAndCheck(t *testing.T, db *DB, path string) {
	t.Helper()

	if err := db.SetMeta(context.Background(), "mode-test", "1"); err != nil {
		t.Fatal(err)
	}

	assertMode(t, path, 0o600)
	assertMode(t, path+"-wal", 0o600)

	if _, err := os.Stat(path + "-shm"); err == nil {
		assertMode(t, path+"-shm", 0o600)
	}
}

func TestOpenCreatesPrivateDatabaseFiles(t *testing.T) {
	withUmask022(t)

	path := filepath.Join(t.TempDir(), "bqui.db")

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = db.Close() }()

	writeAndCheck(t, db, path)
}

func TestOpenTightensAnOlderWorldReadableDatabase(t *testing.T) {
	withUmask022(t)

	path := filepath.Join(t.TempDir(), "bqui.db")

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// An older bqui left the database readable by group and others.
	if err = os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = db.Close() }()

	writeAndCheck(t, db, path)
}

// savedDB makes a database at dir/bqui.db holding one tab, closed.
func savedDB(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "bqui.db")

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	if err = db.SaveTab(context.Background(), Tab{ID: "a", Title: "One", SQL: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}

	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	return path
}

// TestOpenKeepsAReadOnlyDatabaseReadable: a database bqui may read but not
// write still opens and restores its tabs; Open takes away group and other
// access and grants nothing (0444 ends 0400).
func TestOpenKeepsAReadOnlyDatabaseReadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes a read-only file")
	}

	path := savedDB(t)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open of a read-only database: %v", err)
	}

	defer func() { _ = db.Close() }()

	tabs, err := db.Tabs(context.Background())
	if err != nil || len(tabs) != 1 || tabs[0].SQL != "SELECT 1" {
		t.Fatalf("Tabs = %v, %v; want the saved tab", tabs, err)
	}

	assertMode(t, path, 0o400)
}

// TestOpenToleratesChmodFailures: a -wal file SQLite removes between the
// check and the chmod is skipped silently, and a chmod the volume refuses
// is a warning, not a failed Open.
func TestOpenToleratesChmodFailures(t *testing.T) {
	path := savedDB(t)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path+"-wal", nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(path+"-wal", 0o644); err != nil {
		t.Fatal(err)
	}

	old := chmod
	t.Cleanup(func() { chmod = old })

	chmod = func(name string, _ os.FileMode) error {
		if name == path+"-wal" {
			return &os.PathError{Op: "chmod", Path: name, Err: syscall.ENOENT}
		}

		return &os.PathError{Op: "chmod", Path: name, Err: syscall.EPERM}
	}

	var buf bytes.Buffer

	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open with failing chmod: %v", err)
	}

	defer func() { _ = db.Close() }()

	logged := buf.String()
	if !strings.Contains(logged, "stays readable by others") || !strings.Contains(logged, "path="+path+" ") {
		t.Errorf("no warning for the refused chmod of the database: %q", logged)
	}

	if strings.Contains(logged, "-wal") {
		t.Errorf("a vanished -wal was reported: %q", logged)
	}
}
