package store

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// countReads counts the folder reads of Workbooks and Queries, by folder
// base name, until the test ends.
func countReads(t *testing.T) func(dir string) int {
	t.Helper()

	var (
		mu    sync.Mutex
		reads = map[string]int{}
	)

	orig := listDir
	listDir = func(dir string, n int) ([]fs.DirEntry, bool, error) {
		mu.Lock()
		reads[filepath.Base(dir)]++
		mu.Unlock()

		return orig(dir, n)
	}

	t.Cleanup(func() { listDir = orig })

	return func(dir string) int {
		mu.Lock()
		defer mu.Unlock()

		return reads[dir]
	}
}

func cacheLibrary(t *testing.T, workbooks ...string) *Library {
	t.Helper()

	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	for _, w := range workbooks {
		if _, err := l.CreateWorkbook(w, time.Now()); err != nil {
			t.Fatal(err)
		}

		if _, err := l.CreateQuery(w, "SELECT 1"); err != nil {
			t.Fatal(err)
		}
	}

	return l
}

func TestCachedQueriesReadsOnce(t *testing.T) {
	l := cacheLibrary(t, "wb")
	reads := countReads(t)

	for range 2 {
		if qs, _, err := l.CachedQueries("wb"); err != nil || len(qs) != 1 {
			t.Fatalf("listing = %v %v", names(qs), err)
		}
	}

	if n := reads("wb"); n != 1 {
		t.Errorf("two calls read the folder %d times, want 1", n)
	}

	// A file written behind the Library's back within the folder time's
	// granularity (the time does not move) stays unseen until Invalidate.
	keepModTime(t, filepath.Join(l.Root, "wb"), func() {
		check(t, os.WriteFile(filepath.Join(l.Root, "wb", "outside.sql"), nil, 0o600))
	})

	if qs, _, _ := l.CachedQueries("wb"); len(qs) != 1 || reads("wb") != 1 {
		t.Errorf("before Invalidate: %v, %d reads; want the cached listing", names(qs), reads("wb"))
	}

	l.Invalidate()

	if qs, _, _ := l.CachedQueries("wb"); len(qs) != 2 || reads("wb") != 2 {
		t.Errorf("after Invalidate: %v, %d reads; want 2 queries, 2 reads", names(qs), reads("wb"))
	}
}

// An Invalidate while a read is in flight keeps that read out of the
// cache: the write it reports may have landed after the read.
func TestCachedQueriesInflightInvalidate(t *testing.T) {
	l := cacheLibrary(t, "wb")

	orig := listDir
	t.Cleanup(func() { listDir = orig })

	first := true
	listDir = func(dir string, n int) ([]fs.DirEntry, bool, error) {
		es, truncated, err := orig(dir, n)
		if first {
			first = false

			// The folder time stays put, so only the generation can
			// tell that the listing is stale.
			keepModTime(t, dir, func() {
				check(t, os.WriteFile(filepath.Join(dir, "late.sql"), nil, 0o600))
			})
			l.Invalidate()
		}

		return es, truncated, err
	}

	if qs, _, _ := l.CachedQueries("wb"); len(qs) != 1 {
		t.Fatalf("first listing = %v, want the query read before the write", names(qs))
	}

	if qs, _, _ := l.CachedQueries("wb"); len(qs) != 2 {
		t.Errorf("after an in-flight Invalidate: %v, want 2 queries (stale listing cached)", names(qs))
	}
}

// infoCounter counts the Info calls (one lstat each) made on its entry.
type infoCounter struct {
	fs.DirEntry

	n *int
}

func (e infoCounter) Info() (fs.FileInfo, error) {
	*e.n++

	return e.DirEntry.Info()
}

// A slot listing reads the folder and stats nothing per query; List
// (the tree, whose tooltips show the times) stats each query.
func TestCachedQueriesSkipsModTimes(t *testing.T) {
	l := cacheLibrary(t, "wb")
	check(t, os.WriteFile(filepath.Join(l.Root, "wb", "second.sql"), nil, 0o600))

	orig := listDir
	t.Cleanup(func() { listDir = orig })

	infos := 0
	listDir = func(dir string, n int) ([]fs.DirEntry, bool, error) {
		es, truncated, err := orig(dir, n)
		for i, e := range es {
			es[i] = infoCounter{DirEntry: e, n: &infos}
		}

		return es, truncated, err
	}

	qs, _, err := l.CachedQueries("wb")
	if err != nil || len(qs) != 2 || infos != 0 || !qs[0].Modified.IsZero() {
		t.Errorf("CachedQueries: %v (%v), %d Info calls, modified %v; want 2 queries, 0 calls, zero times",
			names(qs), err, infos, qs[0].Modified)
	}

	ls, err := l.List("wb")
	if err != nil || len(ls.Queries) != 2 || infos != 2 || ls.Queries[0].Modified.IsZero() {
		t.Errorf("List: %d queries (%v), %d Info calls; want 2, 2, with times", len(ls.Queries), err, infos)
	}
}

// keepModTime runs fn, then puts dir's modification time back: a change
// made within the time's granularity.
func keepModTime(t *testing.T, dir string, fn func()) {
	t.Helper()

	info, err := os.Stat(dir)
	check(t, err)
	fn()
	check(t, os.Chtimes(dir, info.ModTime(), info.ModTime()))
}

// touchLater moves dir's modification time a few seconds ahead, as any
// add, remove or rename in it does (made explicit so a coarse clock
// cannot hide it).
func touchLater(t *testing.T, dir string) {
	t.Helper()

	info, err := os.Stat(dir)
	check(t, err)

	later := info.ModTime().Add(3 * time.Second)
	check(t, os.Chtimes(dir, later, later))
}

// A change by another program (or by Workspace.Save re-creating a file)
// moves the folder's time, and the next call reads the folder again
// without any Invalidate.
func TestCachedQueriesSeesFolderChanges(t *testing.T) {
	l := cacheLibrary(t, "wb")
	dir := filepath.Join(l.Root, "wb")
	reads := countReads(t)

	qs, _, err := l.CachedQueries("wb")
	if err != nil || len(qs) != 1 {
		t.Fatalf("listing = %v %v", names(qs), err)
	}

	check(t, os.WriteFile(filepath.Join(dir, "added.sql"), nil, 0o600))
	touchLater(t, dir)

	if got, _, _ := l.CachedQueries("wb"); len(got) != 2 || reads("wb") != 2 {
		t.Errorf("after an add: %v, %d reads; want 2 queries, 2 reads", names(got), reads("wb"))
	}

	check(t, os.Remove(qs[0].Path))
	touchLater(t, dir)

	if got, _, _ := l.CachedQueries("wb"); len(got) != 1 || reads("wb") != 3 {
		t.Errorf("after a remove: %v, %d reads; want 1 query, 3 reads", names(got), reads("wb"))
	}

	// Control: an unchanged folder is not read again.
	if _, _, _ = l.CachedQueries("wb"); reads("wb") != 3 {
		t.Errorf("an unchanged folder was read again (%d reads)", reads("wb"))
	}
}

func TestCachedQueriesLibraryWritesInvalidate(t *testing.T) {
	for _, c := range []struct {
		name  string
		write func(t *testing.T, l *Library, q Query)
	}{
		{"CreateWorkbook", func(t *testing.T, l *Library, _ Query) {
			_, err := l.CreateWorkbook("other", time.Now())
			check(t, err)
		}},
		{"CreateQuery", func(t *testing.T, l *Library, _ Query) {
			_, err := l.CreateQuery("wb", "")
			check(t, err)
		}},
		{"CreateNamedQuery", func(t *testing.T, l *Library, _ Query) {
			_, err := l.CreateNamedQuery("wb", "named", "")
			check(t, err)
		}},
		{"CreateExactQuery", func(t *testing.T, l *Library, _ Query) {
			_, err := l.CreateExactQuery("wb", "exact", "")
			check(t, err)
		}},
		{"RenameWorkbook", func(t *testing.T, l *Library, _ Query) {
			_, err := l.RenameWorkbook("other", "renamed")
			check(t, err)
		}},
		{"MoveQuery", func(t *testing.T, l *Library, q Query) {
			_, err := l.MoveQuery(q, "wb", "moved")
			check(t, err)
		}},
		{"DuplicateQuery", func(t *testing.T, l *Library, q Query) {
			_, err := l.DuplicateQuery(q)
			check(t, err)
		}},
		{"ImportQueries", func(t *testing.T, l *Library, _ Query) {
			old := filepath.Join(t.TempDir(), "queries")
			check(t, os.Mkdir(old, dirPerm))
			check(t, WriteQuery(SavedQuery{Path: filepath.Join(old, "a.sql")}, "SELECT 1"))

			moved, err := l.ImportQueries(old)
			if err != nil || !moved {
				t.Fatalf("import = %v %v", moved, err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := cacheLibrary(t, "wb", "other")

			qs, _, err := l.CachedQueries("wb")
			if err != nil || len(qs) != 1 {
				t.Fatalf("listing = %v %v", names(qs), err)
			}

			reads := countReads(t)

			// The folder time stays put, so only the write's own
			// Invalidate can make the next call read again.
			keepModTime(t, filepath.Join(l.Root, "wb"), func() { c.write(t, l, qs[0]) })

			if _, _, err := l.CachedQueries("wb"); err != nil || reads("wb") != 1 {
				t.Errorf("after %s: %d reads of wb (%v), want 1", c.name, reads("wb"), err)
			}
		})
	}
}

func check(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

// A write that lands while the folder is read, and moves its time, is
// seen by the next call without any Invalidate: the folder time kept
// with the listing is taken before the read, so it is the older one.
func TestCachedQueriesWriteDuringRead(t *testing.T) {
	l := cacheLibrary(t, "wb")

	orig := listDir
	t.Cleanup(func() { listDir = orig })

	first := true
	listDir = func(dir string, n int) ([]fs.DirEntry, bool, error) {
		es, truncated, err := orig(dir, n)
		if first {
			first = false

			check(t, os.WriteFile(filepath.Join(dir, "late.sql"), nil, 0o600))
			touchLater(t, dir)
		}

		return es, truncated, err
	}

	if qs, _, _ := l.CachedQueries("wb"); len(qs) != 1 {
		t.Fatalf("first listing = %v, want the query read before the write", names(qs))
	}

	if qs, _, _ := l.CachedQueries("wb"); len(qs) != 2 {
		t.Errorf("after a write during the read: %v, want 2 queries", names(qs))
	}
}

// A folder that cannot be read while its time stays put (a mode change)
// is listed again once readable: the failed read was not cached. A
// missing folder could not tell the two apart, since its stat fails too.
func TestCachedQueriesPermissionErrorNotCached(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any folder")
	}

	l := cacheLibrary(t, "wb")
	dir := filepath.Join(l.Root, "wb")

	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	if _, _, err := l.CachedQueries("wb"); err != nil {
		t.Fatal(err)
	}

	check(t, os.Chmod(dir, 0))
	l.Invalidate()

	if _, _, err := l.CachedQueries("wb"); err == nil {
		t.Fatal("no error on an unreadable folder")
	}

	check(t, os.Chmod(dir, 0o755))

	if qs, _, err := l.CachedQueries("wb"); err != nil || len(qs) != 1 {
		t.Errorf("readable again: %v %v, want one query", names(qs), err)
	}
}

// A failed read is not kept: the next call reads again, and lists the
// folder once it can be read.
func TestCachedQueriesRetriesErrors(t *testing.T) {
	l := cacheLibrary(t)
	reads := countReads(t)

	for range 2 {
		if _, _, err := l.CachedQueries("missing"); err == nil {
			t.Error("listing a missing workbook did not fail")
		}
	}

	if n := reads("missing"); n != 2 {
		t.Errorf("a missing workbook was read %d times, want 2", n)
	}

	check(t, os.Mkdir(filepath.Join(l.Root, "missing"), dirPerm))
	check(t, os.WriteFile(filepath.Join(l.Root, "missing", "q.sql"), nil, 0o600))

	if qs, _, err := l.CachedQueries("missing"); err != nil || len(qs) != 1 {
		t.Errorf("once created: %v %v, want one query", names(qs), err)
	}
}

func TestCachedQueriesEvictsLeastRecentlyUsed(t *testing.T) {
	wbs := make([]string, maxCachedListings+1)
	for i := range wbs {
		wbs[i] = fmt.Sprintf("w%02d", i)
	}

	l := cacheLibrary(t, wbs...)
	reads := countReads(t)

	// Fill the cache, touching w00 last so that w01 is the oldest.
	for _, w := range wbs[1:maxCachedListings] {
		_, _, _ = l.CachedQueries(w)
	}

	_, _, _ = l.CachedQueries(wbs[0])
	_, _, _ = l.CachedQueries(wbs[maxCachedListings]) // evicts w01

	if n := len(l.cache.listings); n > maxCachedListings {
		t.Errorf("%d listings cached, cap %d", n, maxCachedListings)
	}

	_, _, _ = l.CachedQueries(wbs[0])
	if n := reads(wbs[0]); n != 1 {
		t.Errorf("the most recently used listing was read %d times, want 1", n)
	}

	_, _, _ = l.CachedQueries(wbs[1])
	if n := reads(wbs[1]); n != 2 {
		t.Errorf("the least recently used listing was read %d times, want 2 (evicted)", n)
	}
}

// TestCachedQueriesRace runs listings and invalidations at once; run it
// with -race.
func TestCachedQueriesRace(t *testing.T) {
	l := cacheLibrary(t, "a", "b")

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			for range 200 {
				if i%4 == 0 {
					l.Invalidate()

					continue
				}

				if qs, _, err := l.CachedQueries([]string{"a", "b"}[i%2]); err != nil || len(qs) != 1 {
					t.Errorf("listing = %v %v", names(qs), err)

					return
				}
			}
		})
	}

	wg.Wait()
}
