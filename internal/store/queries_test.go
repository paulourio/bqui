package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestListQueriesBoundedReportsTruncation(t *testing.T) {
	dir := t.TempDir()
	writeSparse(t, filepath.Join(dir, "a.sql"), "SELECT 1\n", 10)

	list, truncated, err := ListQueriesBounded(dir)
	if err != nil || truncated || len(list) != 1 {
		t.Fatalf("untruncated: len=%d truncated=%v err=%v", len(list), truncated, err)
	}

	// Crossing fsbound.DefaultLimits.MaxDepth (8) sets truncated=true.
	writeSparse(t, filepath.Join(dir, "1", "2", "3", "4", "5", "6", "7", "8", "9", "deep.sql"), "SELECT 1\n", 10)

	list, truncated, err = ListQueriesBounded(dir)
	if err != nil || !truncated || len(list) != 1 {
		t.Fatalf("depth-truncated: len=%d truncated=%v err=%v", len(list), truncated, err)
	}
}

func TestWriteQueryAndCreateQueryEnforceMaxQueryBytes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.sql")

	// WriteQuery: exact limit succeeds, 1 byte over fails with ErrTooLarge and leaves no file.
	at := strings.Repeat("a", MaxQueryBytes-1) // + trailing '\n' == MaxQueryBytes
	if err := WriteQuery(SavedQuery{Path: p}, at); err != nil {
		t.Fatalf("WriteQuery at cap: %v", err)
	}

	overPath := filepath.Join(dir, "over.sql")
	if err := WriteQuery(SavedQuery{Path: overPath}, at+"x"); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("WriteQuery over cap: err=%v, want ErrTooLarge", err)
	}

	if _, err := os.Stat(overPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("WriteQuery over cap created file: %v", err)
	}

	// Library.CreateQuery: MaxNewQueryTextBytes succeeds and opens; +1 byte fails and writes nothing.
	lib, err := OpenLibrary(t.TempDir(), "default")
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if _, err = lib.CreateQuery(wb.Name, strings.Repeat("a", MaxNewQueryTextBytes+1)); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("CreateQuery over cap: err=%v, want ErrTooLarge", err)
	}

	qs, _, err := lib.Queries(wb.Name)
	if err != nil || len(qs) != 0 {
		t.Fatalf("CreateQuery over cap left files: %+v, %v", qs, err)
	}

	q, err := lib.CreateQuery(wb.Name, strings.Repeat("a", MaxNewQueryTextBytes))
	if err != nil {
		t.Fatalf("CreateQuery at cap: %v", err)
	}

	if _, _, err := ReadQuery(q.Path); err != nil {
		t.Fatalf("ReadQuery on CreateQuery at cap failed: %v", err)
	}
}
