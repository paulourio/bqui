package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

func TestWriteDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any file")
	}

	dir := t.TempDir()

	write := func(path string, perm fs.FileMode) {
		t.Helper()

		if err := os.WriteFile(path, []byte("SELECT 1\n"), perm); err != nil {
			t.Fatal(err)
		}
	}

	ro := filepath.Join(dir, "ro_file.sql")
	write(ro, 0o444)

	rw := filepath.Join(dir, "rw.sql")
	write(rw, 0o644)

	lockedDir := filepath.Join(dir, "locked")
	if err := os.Mkdir(lockedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	inLocked := filepath.Join(lockedDir, "q.sql")
	write(inLocked, 0o644)

	if err := os.Chmod(lockedDir, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })

	// A link in a writable folder to a file in a read-only folder: the
	// write replaces the target, so the target's folder decides.
	link := filepath.Join(dir, "link.sql")
	if err := os.Symlink(inLocked, link); err != nil {
		t.Fatal(err)
	}

	dangling := filepath.Join(dir, "dangling.sql")
	if err := os.Symlink(filepath.Join(dir, "gone.sql"), dangling); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name, path     string
		denied, folder bool
	}{
		{"read-only file", ro, true, false},
		{"read-only folder", inLocked, true, true},
		{"link into a read-only folder", link, true, true},
		{"writable file", rw, false, false},
		{"missing file", filepath.Join(dir, "missing.sql"), false, false},
		{"folder", dir, false, false},
		{"dangling link", dangling, false, false},
	} {
		got := WriteDenied(c.path)
		if (got != nil) != c.denied || ReadOnly(c.path) != c.denied {
			t.Errorf("%s: WriteDenied = %v, ReadOnly = %v, want denied %v", c.name, got, ReadOnly(c.path), c.denied)

			continue
		}

		if got == nil {
			continue
		}

		if got.Folder != c.folder || !errors.Is(got, fs.ErrPermission) {
			t.Errorf("%s: Folder = %v (want %v), wraps ErrPermission %v", c.name, got.Folder, c.folder, errors.Is(got, fs.ErrPermission))
		}
	}

	err := WriteQuery(SavedQuery{Path: ro}, "SELECT 2")
	if _, ok := errors.AsType[*ReadOnlyError](err); !ok || err.Error() != "store: ro_file.sql is read-only: permission denied" {
		t.Errorf("WriteQuery on a read-only file: %v", err)
	}

	err = WriteQuery(SavedQuery{Path: inLocked}, "SELECT 2")
	if _, ok := errors.AsType[*ReadOnlyError](err); !ok || err.Error() != "store: the folder of q.sql is read-only: permission denied" {
		t.Errorf("WriteQuery in a read-only folder: %v", err)
	}
}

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

func TestCRLFHeaderAndBlankLineRoundTrip(t *testing.T) {
	dir := t.TempDir()

	// CRLF header in QueryID and truncated >64 KiB CRLF header.
	p := filepath.Join(dir, "crlf.sql")
	if err := os.WriteFile(p, []byte("/* bqui\r\nid = \"crlf-1\"\r\n*/\r\nSELECT 1;\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if id, err := QueryID(p); err != nil || id != "crlf-1" {
		t.Fatalf("QueryID(crlf) = %q, %v; want crlf-1", id, err)
	}

	l, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	// Truncated >64 KiB CRLF header must mark IDScan incomplete rather than silent "".
	bigCRLF := filepath.Join(dir, "big-crlf.sql")
	pad := "/* bqui\r\nid = \"x\"\r\n#" + strings.Repeat("p", listHeadBytes) + "\r\n*/\r\nSELECT 1\r\n"
	if werr := os.WriteFile(bigCRLF, []byte(pad), 0o600); werr != nil {
		t.Fatal(werr)
	}

	scan, err := l.QueryIDs(t.Context(), DefaultFindLimits)
	if err != nil || !scan.Truncated || !scan.IDs["crlf-1"] {
		t.Fatalf("QueryIDs(crlf): scan=%+v err=%v", scan, err)
	}

	// Empty and leading-newline bodies with and without headers round-trip identically.
	for _, tc := range []struct {
		name string
		q    SavedQuery
		sql  string
	}{
		{"empty_with_id", SavedQuery{Path: filepath.Join(dir, "e1.sql"), ID: "id1"}, ""},
		{"single_blank_with_id", SavedQuery{Path: filepath.Join(dir, "e2.sql"), ID: "id2"}, "\n"},
		{"two_blanks_plain", SavedQuery{Path: filepath.Join(dir, "e3.sql")}, "\n\nSELECT 1\n"},
	} {
		if err := WriteQuery(tc.q, tc.sql); err != nil {
			t.Fatalf("%s WriteQuery: %v", tc.name, err)
		}
		_, got, err := ReadQuery(tc.q.Path)
		if err != nil || got != tc.sql {
			t.Fatalf("%s ReadQuery = %q, %v; want %q", tc.name, got, err, tc.sql)
		}
	}
}

// TestWriteQueryFollowsLinksAndKeepsPermissions: a write through a
// symbolic link changes the file it points at and keeps the link (so
// the canonical path and the sidecar stay put); an existing file keeps
// its permissions; a read-only file and a dangling link are refused and
// left alone. A new file, written 0600, is the control.
func TestWriteQueryFollowsLinksAndKeepsPermissions(t *testing.T) {
	dir := t.TempDir()

	read := func(path string) string {
		t.Helper()

		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	fresh := filepath.Join(dir, "new.sql")
	if err := WriteQuery(SavedQuery{Path: fresh}, "SELECT 'new'"); err != nil {
		t.Fatal(err)
	}

	if info, _ := os.Stat(fresh); info.Mode().Perm() != 0o600 || !strings.Contains(read(fresh), "SELECT 'new'") {
		t.Errorf("new file: mode %v, %q", info.Mode().Perm(), read(fresh))
	}

	target := filepath.Join(dir, "target.sql")
	if err := os.WriteFile(target, []byte("SELECT 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(dir, "link.sql")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	canon, sidecar := CanonicalPath(link), SidecarPath(link)

	if err := WriteQuery(SavedQuery{Path: link}, "SELECT 'through the link'"); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v, %v", info, err)
	}

	if !strings.Contains(read(target), "SELECT 'through the link'") || CanonicalPath(link) != canon || SidecarPath(link) != sidecar {
		t.Errorf("target %q, canonical %s (was %s), sidecar %s (was %s)", read(target), CanonicalPath(link), canon, SidecarPath(link), sidecar)
	}

	if info, _ := os.Stat(target); info.Mode().Perm() != 0o644 {
		t.Errorf("target mode = %v, want 0644 kept", info.Mode().Perm())
	}

	dangling := filepath.Join(dir, "dangling.sql")
	if err := os.Symlink(filepath.Join(dir, "gone.sql"), dangling); err != nil {
		t.Fatal(err)
	}

	if err := WriteQuery(SavedQuery{Path: dangling}, "SELECT 2"); err == nil {
		t.Error("a write through a dangling link succeeded")
	}

	if info, err := os.Lstat(dangling); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the dangling link changed: %v, %v", info, err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root writes any file")
	}

	ro := filepath.Join(dir, "fixed.sql")
	if err := os.WriteFile(ro, []byte("SELECT 1\n"), 0o444); err != nil {
		t.Fatal(err)
	}

	if err := WriteQuery(SavedQuery{Path: ro}, "SELECT 'overwritten'"); !errors.Is(err, fs.ErrPermission) || read(ro) != "SELECT 1\n" || !ReadOnly(ro) {
		t.Errorf("read-only file: %v, %q", err, read(ro))
	}

	if ReadOnly(target) || ReadOnly(dir) || ReadOnly(filepath.Join(dir, "missing.sql")) {
		t.Error("ReadOnly is true for a writable file, a folder or a missing file")
	}

	// A writable file in a read-only folder cannot be replaced either.
	lockedDir := filepath.Join(dir, "locked")
	inLocked := filepath.Join(lockedDir, "q.sql")

	if err := os.Mkdir(lockedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(inLocked, []byte("SELECT 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(lockedDir, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })

	if !ReadOnly(inLocked) {
		t.Error("ReadOnly is false for a writable file in a read-only folder")
	}
}

// A bqui header written with CRLF line ends is read, so EnsureID keeps its
// ID instead of minting a new one and writing a second header.
func TestReadQueryCRLFHeader(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "q.sql")
	crlfFile := "/* bqui\r\nid = \"11111111-2222-4333-8444-555555555555\"\r\nproject = \"analytics-prod\"\r\n*/\r\nSELECT 1;\r\n"
	if err := os.WriteFile(p, []byte(crlfFile), 0o600); err != nil {
		t.Fatal(err)
	}

	meta, body, err := ReadQuery(p)
	if err != nil {
		t.Fatalf("ReadQuery: %v", err)
	}

	if meta.ID != "11111111-2222-4333-8444-555555555555" || meta.Project != "analytics-prod" {
		gotID, eerr := EnsureID(p)
		if eerr != nil {
			t.Fatalf("EnsureID: %v", eerr)
		}

		rawAfter, _ := os.ReadFile(p)
		t.Errorf("CRLF header not read (ID %q, project %q, body %q); EnsureID minted %q and wrote:\n%s",
			meta.ID, meta.Project, body, gotID, string(rawAfter))
	}
}

// WriteQuery then ReadQuery gives back a body that starts with blank lines
// unchanged.
func TestWriteQueryKeepsLeadingBlankLines(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "leading.sql")
	origSQL := "\n\nSELECT 1;\n"

	if err := WriteQuery(SavedQuery{Path: p, ID: "11111111-2222-4333-8444-555555555555"}, origSQL); err != nil {
		t.Fatalf("WriteQuery: %v", err)
	}

	_, gotSQL, err := ReadQuery(p)
	if err != nil {
		t.Fatalf("ReadQuery: %v", err)
	}

	if gotSQL != origSQL {
		t.Errorf("WriteQuery then ReadQuery: wrote %q, read back %q", origSQL, gotSQL)
	}
}
