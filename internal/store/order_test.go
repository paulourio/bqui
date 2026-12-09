package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Sort by Name clears a folder's saved order: the folder lists in the default
// order again, folders before queries.
func TestHasOrderAndClear(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	for rel, body := range map[string]string{"root.sql": "SELECT 0", "models/a.sql": "SELECT 1"} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	l, err := OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)

	if l.HasOrder("") {
		t.Fatal("a new library has a custom order")
	}

	if err := l.Reorder("", []string{"root.sql", "models"}); err != nil {
		t.Fatal(err)
	}

	if !l.HasOrder("") {
		t.Fatal("Reorder saved no custom order")
	}

	if tree := l.ReadTree(context.Background(), DefaultTreeLimits); len(tree.Children) != 2 || tree.Children[0].IsDir {
		t.Fatalf("reordered root = %+v, want root.sql first", tree.Children)
	}

	if err := l.Reorder("", nil); err != nil {
		t.Fatal(err)
	}

	if l.HasOrder("") {
		t.Error("the custom order survived clearing it")
	}

	if tree := l.ReadTree(context.Background(), DefaultTreeLimits); len(tree.Children) != 2 || !tree.Children[0].IsDir {
		t.Errorf("cleared root = %+v, want the folder first again", tree.Children)
	}
}
