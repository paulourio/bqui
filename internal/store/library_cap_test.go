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

	if ls.Limit != MaxFolderEntries {
		t.Errorf("List limit = %d, want %d", ls.Limit, MaxFolderEntries)
	}
}

// SetFolderLimit lowers the bound of one library's listings, workbook
// folders and the library folder alike, and a listing names the bound it
// applied. Out-of-range limits give MaxFolderEntries back.
func TestSetFolderLimit(t *testing.T) {
	const limit = 3

	for _, c := range []struct {
		name          string
		n             int
		wantTruncated bool
	}{
		{name: "over", n: limit + 1, wantTruncated: true},
		{name: "at", n: limit},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
			if err != nil {
				t.Fatal(err)
			}

			if got := l.FolderLimit(); got != MaxFolderEntries {
				t.Errorf("a new library's FolderLimit = %d, want %d", got, MaxFolderEntries)
			}

			l.SetFolderLimit(limit)

			if err = os.Mkdir(filepath.Join(l.Root, "wb"), dirPerm); err != nil {
				t.Fatal(err)
			}

			fillFolder(t, filepath.Join(l.Root, "wb"), "q", sqlExt, c.n, false)
			fillFolder(t, l.Root, "w", "", c.n-1, true) // with wb: n folders

			ls, err := l.List("wb")
			if err != nil {
				t.Fatal(err)
			}

			if len(ls.Queries) != min(c.n, limit) || ls.Truncated != c.wantTruncated || ls.Limit != limit {
				t.Errorf("List = %d queries, truncated %v, limit %d; want %d, %v, %d",
					len(ls.Queries), ls.Truncated, ls.Limit, min(c.n, limit), c.wantTruncated, limit)
			}

			wbs, truncated, err := l.Workbooks()
			if err != nil {
				t.Fatal(err)
			}

			if len(wbs) != min(c.n, limit) || truncated != c.wantTruncated {
				t.Errorf("Workbooks = %d, truncated %v; want %d, %v", len(wbs), truncated, min(c.n, limit), c.wantTruncated)
			}
		})
	}

	l := &Library{}
	for _, n := range []int{0, -1, MaxFolderEntries + 1} {
		l.SetFolderLimit(2)
		l.SetFolderLimit(n)

		if got := l.FolderLimit(); got != MaxFolderEntries {
			t.Errorf("SetFolderLimit(%d): FolderLimit = %d, want %d", n, got, MaxFolderEntries)
		}
	}

	if l.SetFolderLimit(MaxFolderEntries); l.FolderLimit() != MaxFolderEntries {
		t.Errorf("SetFolderLimit(MaxFolderEntries): FolderLimit = %d", l.FolderLimit())
	}
}
