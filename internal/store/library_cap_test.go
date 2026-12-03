package store

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fillFolder makes n empty files (or folders) named <prefix>NNNNN<ext>.
func fillFolder(t *testing.T, dir, prefix, ext string, n int, folders bool) {
	t.Helper()

	for i := range n {
		p := filepath.Join(dir, fmt.Sprintf("%s%05d%s", prefix, i, ext))

		var err error
		if folders {
			err = os.Mkdir(p, dirPerm)
		} else {
			err = os.WriteFile(p, nil, 0o600)
		}

		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestQueriesCapsFolderEntries(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name          string
		sql, txt      int
		wantMax       int
		wantMin       int
		wantTruncated bool
	}{
		{name: "over", sql: MaxFolderEntries + 1, wantMin: MaxFolderEntries, wantMax: MaxFolderEntries, wantTruncated: true},
		{name: "at", sql: MaxFolderEntries, wantMin: MaxFolderEntries, wantMax: MaxFolderEntries},
		// Every entry counts toward the bound, not only queries.
		{name: "other files", sql: 3, txt: MaxFolderEntries, wantMax: 3, wantTruncated: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(l.Root, c.name)
			if err := os.Mkdir(dir, dirPerm); err != nil {
				t.Fatal(err)
			}

			fillFolder(t, dir, "q", sqlExt, c.sql, false)
			fillFolder(t, dir, "t", ".txt", c.txt, false)

			qs, truncated, err := l.Queries(c.name)
			if err != nil {
				t.Fatal(err)
			}

			if len(qs) < c.wantMin || len(qs) > c.wantMax || truncated != c.wantTruncated {
				t.Errorf("%d queries, truncated %v; want %d..%d, %v", len(qs), truncated, c.wantMin, c.wantMax, c.wantTruncated)
			}
		})
	}
}

func TestWorkbooksCapsFolderEntries(t *testing.T) {
	for _, c := range []struct {
		name          string
		n             int
		wantTruncated bool
	}{
		{name: "over", n: MaxFolderEntries + 1, wantTruncated: true},
		{name: "under", n: MaxFolderEntries - 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
			if err != nil {
				t.Fatal(err)
			}

			fillFolder(t, l.Root, "w", "", c.n, true)

			wbs, truncated, err := l.Workbooks()
			if err != nil {
				t.Fatal(err)
			}

			want := min(c.n, MaxFolderEntries)
			if len(wbs) != want || truncated != c.wantTruncated {
				t.Errorf("%d workbooks, truncated %v; want %d, %v", len(wbs), truncated, want, c.wantTruncated)
			}
		})
	}
}

// List reports the entries it read, of every kind: the cost a caller
// budgets, which the query count understates.
func TestListCountsEntries(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(l.Root, "wb")
	if err = os.Mkdir(dir, dirPerm); err != nil {
		t.Fatal(err)
	}

	fillFolder(t, dir, "q", sqlExt, 2, false)
	fillFolder(t, dir, "t", ".txt", 5, false)
	fillFolder(t, dir, "d", "", 1, true)

	ls, err := l.List("wb")
	if err != nil || len(ls.Queries) != 2 || ls.Entries != 8 || ls.Truncated {
		t.Errorf("List = %d queries, %d entries, truncated %v (%v); want 2, 8, false", len(ls.Queries), ls.Entries, ls.Truncated, err)
	}
}
