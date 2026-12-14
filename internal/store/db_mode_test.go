//go:build unix

package store

import (
	"context"
	"os"
	"path/filepath"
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
