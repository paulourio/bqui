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
}
