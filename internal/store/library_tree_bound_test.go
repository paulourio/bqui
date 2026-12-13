package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func treeQueryCount(t Tree) int {
	n := 0
	t.WalkQueries(func(Query) bool { n++; return true })

	return n
}

func TestReadTreeCountsEveryEntryAgainstMaxEntries(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	for i := range 250 {
		for _, p := range []string{filepath.Join(root, fmt.Sprintf("r_%03d.sql", i)), filepath.Join(sub, fmt.Sprintf("s_%03d.sql", i))} {
			if err := os.WriteFile(p, []byte("SELECT 1;\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	lib, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	// 501 entries on disk: 250 + 1 folder at the root, 250 in sub.
	for _, c := range []struct {
		max       int
		wantCut   bool
		wantCount int
	}{
		{50, true, -1},
		{300, true, -1},
		{501, false, 500}, // control: exactly the bound
		{502, false, 500},
	} {
		tree := lib.ReadTree(context.Background(), TreeLimits{MaxEntries: c.max, MaxDepth: 8, MaxFolderEntries: 500})
		n := treeQueryCount(tree)

		if n > c.max {
			t.Errorf("MaxEntries=%d: returned %d queries", c.max, n)
		}

		if tree.HitEntryLimit != c.wantCut {
			t.Errorf("MaxEntries=%d: HitEntryLimit = %v, want %v", c.max, tree.HitEntryLimit, c.wantCut)
		}

		if c.wantCount >= 0 && n != c.wantCount {
			t.Errorf("MaxEntries=%d: returned %d queries, want %d", c.max, n, c.wantCount)
		}

		cutShown := tree.RootTruncated || tree.SkippedDirs > 0
		for _, d := range tree.Dirs {
			cutShown = cutShown || d.Truncated
		}

		if c.wantCut && !cutShown {
			t.Errorf("MaxEntries=%d: the cut is not shown (RootTruncated, SkippedDirs, DirNode.Truncated all unset)", c.max)
		}
	}

	// A folder cut by the budget says how many of its entries were read.
	tree := lib.ReadTree(context.Background(), TreeLimits{MaxEntries: 300, MaxDepth: 8, MaxFolderEntries: 500})
	if len(tree.Dirs) != 1 || !tree.Dirs[0].Truncated || tree.Dirs[0].Limit != 49 || len(tree.Dirs[0].Queries) != 49 {
		t.Errorf("budget-cut folder = %+v, want Truncated with Limit 49 and 49 queries", tree.Dirs)
	}
}

func TestWalkersAtExactEntryBound(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "empty_dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	for i := range 3 {
		body := fmt.Sprintf("/* bqui\nid = \"00000000-0000-4000-8000-00000000000%d\"\n*/\nSELECT %d;\n", i+1, i+1)
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("q_%d.sql", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	lib, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	origMax := DefaultFindLimits.MaxEntries
	t.Cleanup(func() { DefaultFindLimits.MaxEntries = origMax })

	ctx := context.Background()

	// 4 entries: 3 queries and an empty folder. At 4 nothing is left out;
	// at 3 the folder is.
	for _, c := range []struct {
		max  int
		want bool
	}{{4, false}, {3, true}} {
		DefaultFindLimits.MaxEntries = c.max
		lim := FindLimits{MaxEntries: c.max, MaxBytes: 1 << 20}

		found, err := lib.FindQuery(ctx, lim, "", 0, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}

		ids, err := lib.QueryIDs(ctx, lim)
		if err != nil {
			t.Fatal(err)
		}

		walked, err := lib.WalkPickerQueries(ctx, func(Query) {})
		if err != nil {
			t.Fatal(err)
		}

		if found.Truncated != c.want || ids.Truncated != c.want || walked != c.want {
			t.Errorf("MaxEntries=%d: FindQuery=%v QueryIDs=%v WalkPickerQueries=%v, want %v",
				c.max, found.Truncated, ids.Truncated, walked, c.want)
		}

		tree := lib.ReadTree(ctx, TreeLimits{MaxEntries: c.max, MaxDepth: 8})
		// Which 3 of the 4 entries a cut root keeps follows the disk order.
		if n := treeQueryCount(tree); tree.HitEntryLimit != c.want || n > c.max || (!c.want && n != 3) {
			t.Errorf("MaxEntries=%d: ReadTree HitEntryLimit=%v queries=%d, want %v", c.max, tree.HitEntryLimit, n, c.want)
		}
	}
}
