package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/fsbound"
)

// writeSparse writes header followed by zeros up to size bytes, without
// using the disk space.
func writeSparse(t *testing.T, path, header string, size int64) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(header), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

func TestListQueriesStaysBounded(t *testing.T) {
	dir := t.TempDir()
	huge := filepath.Join(dir, "dump.sql")
	writeSparse(t, huge, "/* bqui\ntitle = \"Dump\"\n*/\nINSERT ", MaxQueryBytes+1)
	writeSparse(t, filepath.Join(dir, "node_modules", "pkg", "x.sql"), "SELECT 1\n", 10)
	writeSparse(t, filepath.Join(dir, "a", "b", "c", "d", "e", "f", "g", "h", "i", "deep.sql"), "SELECT 1\n", 10)
	writeSparse(t, filepath.Join(dir, "a", "ok.sql"), "SELECT 1\n", 10)

	list, err := ListQueries(dir)
	if err != nil {
		t.Fatal(err)
	}

	// The oversized file lists from its header alone; the dependency tree
	// and the folder nine levels down are left out.
	if len(list) != 2 || list[0].Title != "ok" || list[1].Title != "Dump" {
		t.Fatalf("list = %+v", list)
	}
}

func TestReadQueryRefusesOversizedFile(t *testing.T) {
	dir := t.TempDir()
	over := filepath.Join(dir, "over.sql")
	at := filepath.Join(dir, "at.sql")
	writeSparse(t, over, "SELECT 1\n", MaxQueryBytes+1)
	writeSparse(t, at, "SELECT 1\n", MaxQueryBytes)

	if _, _, err := ReadQuery(over); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("over the limit: err = %v, want ErrTooLarge", err)
	}

	if _, body, err := ReadQuery(at); err != nil || len(body) != MaxQueryBytes {
		t.Fatalf("at the limit: %d bytes, %v", len(body), err)
	}
}
