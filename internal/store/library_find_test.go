package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// findLib builds a library from rel path → body (written verbatim).
func findLib(t *testing.T, files map[string]string) *Library {
	t.Helper()

	l := &Library{Name: "t", Root: t.TempDir()}
	for rel, body := range files {
		p := filepath.Join(l.Root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return l
}

func sparse(t *testing.T, path string, size int64) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(path, size); err != nil { // sparse: no disk cost
		t.Fatal(err)
	}
}

func is(want string) func(string) bool {
	return func(body string) bool { return strings.TrimSpace(body) == want }
}

func find(t *testing.T, l *Library, lim FindLimits, skip string, minSize int64, want string) FindResult {
	t.Helper()

	res, err := l.FindQuery(context.Background(), lim, skip, minSize, is(want))
	if err != nil {
		t.Fatal(err)
	}

	return res
}

func TestFindQueryTreeOrder(t *testing.T) {
	l := findLib(t, map[string]string{
		"b/Untitled-1.sql":  "SELECT 1",
		"a/Untitled-10.sql": "SELECT 1",
		"a/Untitled-2.sql":  "SELECT 1",
		"a/other.sql":       "SELECT 2",
	})

	res := find(t, l, DefaultFindLimits, "", 0, "SELECT 1")
	if !res.Found || res.Query.Workbook != "a" || res.Query.Name != "Untitled-2" {
		t.Fatalf("first match = %+v", res)
	}

	res = find(t, l, DefaultFindLimits, res.Query.Path, 0, "SELECT 1")
	if !res.Found || res.Query.Name != "Untitled-10" {
		t.Fatalf("skip: %+v", res)
	}

	if res = find(t, l, DefaultFindLimits, "", 0, "SELECT 3"); res.Found || res.Truncated {
		t.Fatalf("no match: %+v", res)
	}
}

func TestFindQueryLooksWhereTheTreeDoes(t *testing.T) {
	l := findLib(t, map[string]string{
		"a/.hidden.sql":         "SELECT 1",
		"a/.query-x.sql":        "SELECT 1",
		"node_modules/x.sql":    "SELECT 1",
		"dbt_packages/x.sql":    "SELECT 1",
		"target/x.sql":          "SELECT 1",
		".git/x.sql":            "SELECT 1",
		"a/notes.txt":           "SELECT 1",
		"a/old/x.sql":           "SELECT 8", // nested subfolders are shown and searched
		"models/Untitled-1.sql": "SELECT 9",
	})

	if res := find(t, l, DefaultFindLimits, "", 0, "SELECT 1"); res.Found {
		t.Fatalf("found a file the tree hides: %+v", res)
	}

	if res := find(t, l, DefaultFindLimits, "", 0, "SELECT 8"); !res.Found || res.Query.Workbook != "a/old" {
		t.Fatalf("nested folder a/old not searched: %+v", res)
	}

	if res := find(t, l, DefaultFindLimits, "", 0, "SELECT 9"); !res.Found || res.Query.Workbook != "models" {
		t.Fatalf("folder models not searched: %+v", res)
	}

	if err := os.Symlink(filepath.Join(l.Root, "models", "Untitled-1.sql"), filepath.Join(l.Root, "a", "link.sql")); err != nil {
		t.Fatal(err)
	}

	if res := find(t, l, DefaultFindLimits, filepath.Join(l.Root, "models", "Untitled-1.sql"), 0, "SELECT 9"); res.Found {
		t.Fatalf("followed a symbolic link: %+v", res)
	}
}

func TestFindQueryMinSize(t *testing.T) {
	l := findLib(t, map[string]string{"a/short.sql": "x", "a/long.sql": "SELECT 1"})

	res := find(t, l, DefaultFindLimits, "", int64(len("SELECT 1")), "SELECT 1")
	if !res.Found || res.Read != 1 {
		t.Fatalf("read %d files, want 1 (the short one skipped): %+v", res.Read, res)
	}
}

func TestFindQueryEntryLimit(t *testing.T) {
	// 1 workbook + 3 files = 4 entries.
	files := map[string]string{"a/q1.sql": "x", "a/q2.sql": "y", "a/q3.sql": "SELECT 1"}

	// Control: exactly at the bound.
	if res := find(t, findLib(t, files), FindLimits{MaxEntries: 4, MaxBytes: 1 << 20}, "", 0, "SELECT 1"); !res.Found || res.Truncated {
		t.Fatalf("at the bound: %+v", res)
	}

	res := find(t, findLib(t, files), FindLimits{MaxEntries: 3, MaxBytes: 1 << 20}, "", 0, "nothing")
	if !res.Truncated || res.Limit != "3 entries" {
		t.Fatalf("over the bound: %+v", res)
	}
}

func TestFindQueryByteLimit(t *testing.T) {
	const mib = 1 << 20

	l := findLib(t, map[string]string{"b/q.sql": "SELECT 1"})
	sparse(t, filepath.Join(l.Root, "a", "big.sql"), 2*mib)

	// Control: the budget holds both files.
	if res := find(t, l, FindLimits{MaxEntries: 100, MaxBytes: 2*mib + 8}, "", 0, "SELECT 1"); !res.Found || res.Truncated {
		t.Fatalf("under the byte bound: %+v", res)
	}

	res := find(t, l, FindLimits{MaxEntries: 100, MaxBytes: 2*mib + 7}, "", 0, "SELECT 1")
	if res.Found || !res.Truncated || res.Limit != "2 MiB" {
		t.Fatalf("over the byte bound: %+v", res)
	}
}

func TestFindQuerySkipsOversizedFile(t *testing.T) {
	l := findLib(t, map[string]string{"b/q.sql": "SELECT 1"})
	sparse(t, filepath.Join(l.Root, "a", "big.sql"), MaxQueryBytes+1)
	sparse(t, filepath.Join(l.Root, "a", "edge.sql"), MaxQueryBytes) // control: read, no match

	res := find(t, l, FindLimits{MaxEntries: 100, MaxBytes: 1 << 30}, "", 0, "SELECT 1")
	if !res.Found || res.Skipped != 1 || res.Read != 2 || res.Query.Workbook != "b" {
		t.Fatalf("oversized: %+v", res)
	}
}

func TestFindQueryCancelled(t *testing.T) {
	l := findLib(t, map[string]string{"a/q.sql": "SELECT 1"})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := l.FindQuery(ctx, DefaultFindLimits, "", 0, is("SELECT 1")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
