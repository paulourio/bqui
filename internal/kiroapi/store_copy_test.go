package kiroapi

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCLIStoreCopyIsBounded: a -wal file over maxStoreBytes is refused
// with an error naming the limit; one at the limit is read.
func TestCLIStoreCopyIsBounded(t *testing.T) {
	old := maxStoreBytes
	maxStoreBytes = 1 << 20
	t.Cleanup(func() { maxStoreBytes = old })

	path, closeWriter := writeWALStore(t, t.TempDir())
	defer closeWriter()

	if err := os.Truncate(path+"-wal", maxStoreBytes); err != nil {
		t.Fatal(err)
	}

	if tok, err := readCLIStoreToken(t, path); err != nil || tok != "wal-tok" {
		t.Fatalf("at the limit: %q, %v", tok, err)
	}

	if err := os.Truncate(path+"-wal", maxStoreBytes+1); err != nil {
		t.Fatal(err)
	}

	if _, err := readCLIStoreToken(t, path); err == nil || !strings.Contains(err.Error(), "1 MiB copy limit") {
		t.Fatalf("over the limit: %v", err)
	}
}

func readCLIStoreToken(t *testing.T, path string) (string, error) {
	t.Helper()

	tok, _, err := readCLIStore(t.Context(), path)

	return tok.Access, err
}

func setCopyHook(t *testing.T, fn func()) {
	t.Helper()

	copyHook = fn
	t.Cleanup(func() { copyHook = nil })
}

// TestCLIStoreLogVanishesDuringCopy: a -wal that Kiro checkpoints away
// between the main file's copy and its own is not "no login": the main
// file, which now holds the log's pages, is read instead.
func TestCLIStoreLogVanishesDuringCopy(t *testing.T) {
	path, closeWriter := writeWALStore(t, t.TempDir())
	closeWriter() // checkpointed: the main file holds the login

	if err := os.WriteFile(path+"-wal", make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}

	setCopyHook(t, func() { _ = os.Remove(path + "-wal") })

	if tok, err := readCLIStoreToken(t, path); err != nil || tok != "wal-tok" {
		t.Fatalf("log gone during the copy: %q, %v", tok, err)
	}
}

// TestCLIStoreLogRestartsDuringCopy: when Kiro checkpoints and restarts
// the log during the copy, the copy pairs an old main file with a new log
// and misses the login; the changed header salt makes it copy again.
func TestCLIStoreLogRestartsDuringCopy(t *testing.T) {
	path, closeWriter := writeWALStore(t, t.TempDir())
	defer closeWriter()

	writer, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	calls := 0

	setCopyHook(t, func() {
		calls++
		if calls > 1 {
			return
		}

		if _, err := writer.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			t.Error(err)
		}

		if _, err := writer.Exec(`INSERT INTO state VALUES ('other', '{}')`); err != nil {
			t.Error(err)
		}
	})

	if tok, err := readCLIStoreToken(t, path); err != nil || tok != "wal-tok" || calls != 2 {
		t.Fatalf("log restarted during the copy: %q, %v, %d copies", tok, err, calls)
	}
}

// TestCopyStoreLogPath keeps the copy beside its log (control for the
// helpers above).
func TestCopyStoreLogPath(t *testing.T) {
	path, closeWriter := writeWALStore(t, t.TempDir())
	defer closeWriter()

	dir := t.TempDir()

	dst, err := copyStore(path, dir)
	if err != nil || dst != filepath.Join(dir, filepath.Base(path)) {
		t.Fatalf("copyStore = %q, %v", dst, err)
	}

	if _, err := os.Stat(dst + "-wal"); err != nil {
		t.Fatal(err)
	}
}
