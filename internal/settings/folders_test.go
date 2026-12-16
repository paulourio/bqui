package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/store"
)

func mkdirs(t *testing.T, root string, dirs ...string) {
	t.Helper()

	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o750); err != nil {
			t.Fatal(err)
		}
	}
}

// The Workbook tab offers the repository above the library, the library's
// folders and the open query's folders, each once and never the library
// root; dependency and hidden folders are left out.
func TestWorkbookFolders(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, "lib")
	mkdirs(t, repo, ".git", "lib/a/b", "lib/c", "lib/node_modules/x", "lib/.hidden")

	for _, f := range []string{"lib/a/b/q.sql", "lib/c/r.sql"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte("SELECT 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	lib, err := store.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	defer lib.Close()

	paths, names, truncated := WorkbookFolders(lib, filepath.Join(lib.Root, "a", "b", "q.sql"), 500)
	if truncated {
		t.Error("cut below the bound")
	}

	want := map[string]string{
		store.CanonicalPath(repo):         "Repo: " + filepath.Base(store.CanonicalPath(repo)),
		filepath.Join(lib.Root, "a"):      "a",
		filepath.Join(lib.Root, "a", "b"): "a/b",
		filepath.Join(lib.Root, "c"):      "c",
	}

	got := map[string]string{}
	for i, p := range paths {
		if _, dup := got[p]; dup {
			t.Errorf("%s listed twice", p)
		}

		got[p] = names[i]
	}

	for p, name := range want {
		if got[p] != name {
			t.Errorf("%s: label %q, want %q (listed: %v)", p, got[p], name, names)
		}
	}

	for _, p := range paths {
		if p == lib.Root || filepath.Base(p) == "node_modules" || filepath.Base(p) == ".hidden" {
			t.Errorf("listed %s", p)
		}
	}

	// A query outside the library adds nothing.
	outside, _, _ := WorkbookFolders(lib, filepath.Join(repo, "elsewhere", "q.sql"), 500)
	if slices.Contains(outside, filepath.Join(repo, "elsewhere")) {
		t.Error("a query outside the library listed its folder")
	}
}

// The list stops at its bound and says so; at the bound exactly it is
// whole (control).
func TestWorkbookFoldersBound(t *testing.T) {
	root := t.TempDir()

	const n = 8
	for i := range n {
		mkdirs(t, root, fmt.Sprintf("wb%02d", i))
	}

	lib, err := store.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	defer lib.Close()

	paths, _, truncated := WorkbookFolders(lib, "", n)
	if truncated || len(paths) != n {
		t.Errorf("at the bound: %d folders, truncated %v; want %d, false", len(paths), truncated, n)
	}

	paths, _, truncated = WorkbookFolders(lib, "", n-1)
	if !truncated || len(paths) != n-1 {
		t.Errorf("past the bound: %d folders, truncated %v; want %d, true", len(paths), truncated, n-1)
	}

	active := filepath.Join(lib.Root, "wb07")
	paths, _, truncated = WorkbookFolders(lib, filepath.Join(active, "q.sql"), 1)
	if !truncated || len(paths) != 1 || paths[0] != active {
		t.Errorf("active workbook missing from %v", paths)
	}
}

func TestWorkbookFoldersOrderAndNestedAncestorsAtCap(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, "lib")
	mkdirs(t, repo, ".git", "lib/a/b", "lib/c")
	for _, f := range []string{"lib/a/b/q.sql", "lib/c/r.sql"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte("SELECT 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	lib, err := store.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	_, names, truncated := WorkbookFolders(lib, filepath.Join(lib.Root, "a", "b", "q.sql"), 500)
	if truncated {
		t.Fatal("unexpected truncation")
	}

	repoLabel := "Repo: " + filepath.Base(store.CanonicalPath(repo))
	idxRepo := slices.Index(names, repoLabel)
	idxA := slices.Index(names, "a")
	idxAB := slices.Index(names, "a/b")
	if idxRepo != 0 || idxAB < idxRepo || idxAB < idxA {
		t.Errorf("non-truncated order scrambled to %v (repo=%d, a=%d, a/b=%d)", names, idxRepo, idxA, idxAB)
	}

	// At cap, both the active nested folder and its enclosing parent workbook remain present in order.
	root2 := t.TempDir()
	for i := range 10 {
		q := filepath.Join(root2, fmt.Sprintf("wb%02d", i), "seed.sql")
		mkdirs(t, root2, fmt.Sprintf("wb%02d", i))
		if werr := os.WriteFile(q, []byte("SELECT 1\n"), 0o600); werr != nil {
			t.Fatal(werr)
		}
	}

	nested := filepath.Join(root2, "wb09", "sub", "q.sql")
	mkdirs(t, root2, "wb09/sub")
	if werr := os.WriteFile(nested, []byte("SELECT 1\n"), 0o600); werr != nil {
		t.Fatal(werr)
	}

	lib2, err := store.OpenFolder(root2)
	if err != nil {
		t.Fatal(err)
	}
	defer lib2.Close()

	// Access the open query via a symlinked alias to root2 (mirroring macOS
	// /var/folders -> /private/var/folders when lib2.Root is canonical).
	aliasRoot := filepath.Join(t.TempDir(), "alias")
	if serr := os.Symlink(root2, aliasRoot); serr != nil {
		t.Fatal(serr)
	}
	aliasNested := filepath.Join(aliasRoot, "wb09", "sub", "q.sql")

	paths2, names2, trunc2 := WorkbookFolders(lib2, aliasNested, 5)
	idxParent := slices.Index(names2, "wb09")
	idxChild := slices.Index(names2, "wb09/sub")
	if !trunc2 || len(names2) != 5 || idxParent < 0 || idxChild < 0 || idxParent >= idxChild {
		t.Fatalf("capped nested ancestors = %v (truncated=%v), want both wb09 and wb09/sub in order", names2, trunc2)
	}
	if paths2[idxParent] != filepath.Join(lib2.Root, "wb09") || paths2[idxChild] != filepath.Join(lib2.Root, "wb09", "sub") {
		t.Errorf("capped ancestor paths = %v, want canonical %s paths", paths2, lib2.Root)
	}
}
