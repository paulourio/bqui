package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepro_CRLFQueryHeaderLostAndDuplicatedOnSave(t *testing.T) {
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
	t.Logf("ReadQuery on CRLF file: ID=%q Project=%q Body=%q", meta.ID, meta.Project, body)
	if meta.ID != "11111111-2222-4333-8444-555555555555" {
		// Demonstrate EnsureID then mints a brand-new ID and writes a SECOND /* bqui */ header!
		gotID, eerr := EnsureID(p)
		if eerr != nil {
			t.Fatalf("EnsureID: %v", eerr)
		}
		rawAfter, _ := os.ReadFile(p)
		t.Errorf("CRLF header was not parsed (meta.ID=%q); EnsureID minted new ID %q and wrote duplicate header:\n%s",
			meta.ID, gotID, string(rawAfter))
	}
}

func TestRepro_WriteReadQueryEatsLeadingBlankLines(t *testing.T) {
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
		t.Errorf("WriteQuery -> ReadQuery ate leading blank line: wrote %q, read back %q", origSQL, gotSQL)
	}
}

func TestRepro_LibraryListAndDuplicatePathTraversalAndLongFilename(t *testing.T) {
	parent := t.TempDir()
	secretDir := filepath.Join(parent, "outside-secret")
	libDir := filepath.Join(parent, "lib")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretSQL := filepath.Join(secretDir, "leak.sql")
	if err := os.WriteFile(secretSQL, []byte("SELECT 'secret';\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	lib, err := OpenFolder(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	// 1. Path traversal via Library.Queries("../outside-secret")
	qs, _, err := lib.Queries("../outside-secret")
	if err == nil && len(qs) > 0 {
		t.Errorf("Library.Queries(\"../outside-secret\") escaped Library.Root %q and listed %q!", lib.Root, qs[0].Path)
	}

	// 2. DuplicateQuery with a 240-byte stem (valid output of SanitizeQueryStem) 3 times overflows 255-byte NAME_MAX.
	longTitle := strings.Repeat("a", 240)
	q, err := lib.CreateNamedQuery("", longTitle, "SELECT 1;\n")
	if err != nil {
		t.Fatalf("CreateNamedQuery(240 chars): %v", err)
	}
	q1, err := lib.DuplicateQuery(q)
	if err != nil {
		t.Fatalf("DuplicateQuery #1: %v", err)
	}
	q2, err := lib.DuplicateQuery(q1)
	if err != nil {
		t.Fatalf("DuplicateQuery #2: %v", err)
	}
	_, err = lib.DuplicateQuery(q2)
	if err != nil {
		t.Errorf("DuplicateQuery #3 failed with un-truncated filename (%d bytes + ' copy.sql'): %v", len(q2.Name), err)
	}
}

func TestRepro_RenameDirSilentlyDropsSidecarsWhenOrphanedDestExists(t *testing.T) {
	libDir := t.TempDir()
	lib, err := OpenFolder(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	// 1. Folder "finance" had rev.sql with a sidecar, then "finance" was removed in Finder/git.
	if _, cerr := lib.CreateDir("finance"); cerr != nil {
		t.Fatal(cerr)
	}
	oldQ, err := lib.CreateNamedQuery("finance", "old_rev", "SELECT 1;\n")
	if err != nil {
		t.Fatal(err)
	}
	if werr := WriteSidecar(oldQ.Path, Sidecar{Chart: json.RawMessage(`{"type":"bar"}`)}); werr != nil {
		t.Fatal(werr)
	}
	if rerr := os.RemoveAll(filepath.Join(libDir, "finance")); rerr != nil {
		t.Fatal(rerr)
	}

	// 2. User creates "drafts/q1.sql" with a sidecar, then renames "drafts" -> "finance" in bqui.
	if _, cerr := lib.CreateDir("drafts"); cerr != nil {
		t.Fatal(cerr)
	}
	q1, err := lib.CreateNamedQuery("drafts", "q1", "SELECT 2;\n")
	if err != nil {
		t.Fatal(err)
	}
	if werr := WriteSidecar(q1.Path, Sidecar{Styles: json.RawMessage(`{"v":1}`)}); werr != nil {
		t.Fatal(werr)
	}

	wb, err := lib.RenameDir("drafts", "finance")
	if err != nil {
		t.Fatalf("RenameDir(drafts -> finance): %v", err)
	}

	movedQ1 := filepath.Join(wb.Path, "q1.sql")
	sc, exists, err := ReadSidecar(movedQ1)
	if err != nil {
		t.Fatalf("ReadSidecar: %v", err)
	}
	if !exists || string(sc.Styles) != `{"v":1}` {
		t.Errorf("RenameDir silently lost q1.sql's sidecar! exists=%v, styles=%s (stranded at %s)",
			exists, string(sc.Styles), SidecarPath(q1.Path))
	}
}

func TestRepro_DBOpenWithHashOrQuestionInPath(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "folder#1")
	dbPath := filepath.Join(dir, "bqui.db")

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	defer func() { _ = db.Close() }()

	if _, serr := os.Stat(dbPath); serr != nil {
		parentEntries, _ := os.ReadDir(parent)
		var pnames []string
		for _, e := range parentEntries {
			pnames = append(pnames, e.Name())
		}
		t.Errorf("Open(%q) did not create bqui.db (err=%v); parent dir holds %v (truncated at '#' and dropped all WAL/busy_timeout pragmas)!",
			dbPath, serr, pnames)
	}
}
