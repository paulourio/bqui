package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/fsbound"
)

func TestLibraryWorkbooksAndQueries(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)

	l, err := OpenLibrary(root, DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	first, err := l.EnsureStarted("SELECT 1", now)
	if err != nil || first.Name != "Untitled-1" || first.Workbook != "workbook-2026-11-27" {
		t.Fatalf("started = %+v %v", first, err)
	}

	if again, _ := l.EnsureStarted("x", now); again.Path != "" {
		t.Errorf("second start created %+v", again)
	}

	w2, _ := l.CreateWorkbook("", now)
	if w2.Name != "workbook-2026-11-27-2" {
		t.Errorf("collision name = %s", w2.Name)
	}

	for range 10 {
		if _, err = l.CreateQuery(first.Workbook, ""); err != nil {
			t.Fatal(err)
		}
	}

	qs, _, _ := l.Queries(first.Workbook)
	if len(qs) != 11 || qs[1].Name != "Untitled-2" || qs[10].Name != "Untitled-11" {
		t.Fatalf("natural order = %v", names(qs))
	}

	// Renames keep the file ID; .sql typed by the user is dropped.
	id, err := EnsureID(first.Path)
	if err != nil || id == "" {
		t.Fatal(err)
	}

	renamed, err := l.MoveQuery(first, first.Workbook, "top words.sql")
	if err != nil || renamed.Name != "top words" {
		t.Fatalf("rename = %+v %v", renamed, err)
	}

	moved, err := l.MoveQuery(renamed, w2.Name, "top words")
	if err != nil {
		t.Fatal(err)
	}

	if got, _ := EnsureID(moved.Path); got != id {
		t.Errorf("id after rename+move = %q, want %q", got, id)
	}

	if _, body, _ := ReadQuery(moved.Path); body != "SELECT 1\n" {
		t.Errorf("body = %q", body)
	}

	if _, err := l.MoveQuery(qs[1], w2.Name, "top words"); !errors.Is(err, ErrExists) {
		t.Errorf("collision = %v", err)
	}

	for _, bad := range []string{"", "   ", "\x00\n"} {
		if _, err := l.MoveQuery(qs[1], first.Workbook, bad); !errors.Is(err, ErrBadName) {
			t.Errorf("name %q = %v", bad, err)
		}
	}

	dup, _ := l.DuplicateQuery(moved)
	if dupID, _ := EnsureID(dup.Path); dup.Name != "top words copy" || dupID == id {
		t.Errorf("duplicate = %+v id %s", dup, dupID)
	}

	if _, err := l.RenameWorkbook(w2.Name, "reports"); err != nil {
		t.Fatal(err)
	}

	if q, ok := l.Find(filepath.Join(l.Root, "reports", "top words.sql")); !ok || q.Workbook != "reports" || q.Name != "top words" {
		t.Errorf("find = %+v %v", q, ok)
	}

	if _, ok := l.Find("/elsewhere/x.sql"); ok {
		t.Error("found a file outside the library")
	}

	wbs, _, _ := l.Workbooks()
	if len(wbs) != 2 || wbs[0].Name != "reports" {
		t.Errorf("workbooks = %+v", wbs)
	}
}

func TestImportQueries(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "queries")
	_ = os.MkdirAll(old, 0o700)
	_ = WriteQuery(SavedQuery{Path: filepath.Join(old, "a.sql"), Title: "Kept"}, "SELECT 1")

	l, _ := OpenLibrary(filepath.Join(root, "libraries"), DefaultLibrary)

	moved, err := l.ImportQueries(old)
	if err != nil || !moved {
		t.Fatalf("import = %v %v", moved, err)
	}

	qs, _, _ := l.Queries("imported")
	if len(qs) != 1 || qs[0].Name != "a" {
		t.Fatalf("imported = %v", names(qs))
	}

	if meta, _, _ := ReadQuery(qs[0].Path); meta.Title != "Kept" {
		t.Errorf("header lost: %+v", meta)
	}

	if moved, _ := l.ImportQueries(old); moved {
		t.Error("imported twice")
	}
}

func TestValidNameAndQueryFileNameBoundaries(t *testing.T) {
	for _, bad := range []string{"", "   ", " leading", "trailing ", "  spaced  ", "\ttab", ".dot", "a/b", "a:b"} {
		if err := ValidName(bad); !errors.Is(err, ErrBadName) {
			t.Errorf("ValidName(%q) = %v, want ErrBadName", bad, err)
		}
	}

	if err := ValidName("valid name"); err != nil {
		t.Errorf("ValidName(\"valid name\") = %v, want nil", err)
	}

	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := l.CreateWorkbook("  spaced  ", time.Now()); !errors.Is(err, ErrBadName) {
		t.Errorf("CreateWorkbook(\"  spaced  \") = %v, want ErrBadName", err)
	}

	for _, title := range []string{
		strings.Repeat("a", 300),
		strings.Repeat("é", 200),
		strings.Repeat("🚀", 100),
		strings.Repeat("a", 250) + "-tail",
	} {
		fn := QueryFileName(title)
		if len(fn) > 255 {
			t.Errorf("QueryFileName len = %d > 255 (%q)", len(fn), fn)
		}

		if !utf8.ValidString(fn) {
			t.Errorf("QueryFileName invalid UTF-8: %q", fn)
		}

		if !strings.HasSuffix(fn, ".sql") {
			t.Errorf("QueryFileName missing .sql: %q", fn)
		}
	}
}

func names(qs []Query) []string {
	var out []string
	for _, q := range qs {
		out = append(out, q.Name)
	}

	return out
}

func TestCreateNamedQuery(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := l.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// Control: a free name gets no suffix.
	q, err := l.CreateNamedQuery(wb.Name, "Query of p.d.v", "SELECT 1")
	if err != nil || q.Name != "Query of p.d.v" || filepath.Base(q.Path) != "Query of p.d.v.sql" {
		t.Fatalf("first = %+v %v", q, err)
	}

	meta, body, err := ReadQuery(q.Path)
	if err != nil || meta.ID != "" || strings.TrimSpace(body) != "SELECT 1" {
		t.Errorf("first file (plain SQL): id %q body %q %v", meta.ID, body, err)
	}

	q2, err := l.CreateNamedQuery(wb.Name, "Query of p.d.v", "SELECT 2")
	if err != nil || q2.Name != "Query of p.d.v-2" {
		t.Fatalf("second = %+v %v", q2, err)
	}

	if _, body, _ := ReadQuery(q.Path); strings.TrimSpace(body) != "SELECT 1" {
		t.Errorf("first file changed: %q", body)
	}

	for _, bad := range []string{"", "   ", "\x00"} {
		if _, err := l.CreateNamedQuery(wb.Name, bad, "SELECT 3"); !errors.Is(err, ErrBadName) {
			t.Errorf("%q: %v", bad, err)
		}
	}

	if qs, _, _ := l.Queries(wb.Name); len(qs) != 2 {
		t.Errorf("queries after bad names = %v", names(qs))
	}
}

// A new query's file holds an ID header, so the SQL it takes is a little
// under MaxQueryBytes: at MaxNewQueryTextBytes the file is exactly
// MaxQueryBytes and opens; one byte more is refused and writes nothing.
func TestCreateNamedQueryBound(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := l.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	at := strings.Repeat("x", MaxNewQueryTextBytes)

	q, err := l.CreateNamedQuery(wb.Name, "at", at)
	if err != nil {
		t.Fatalf("at the bound: %v", err)
	}

	info, statErr := os.Stat(q.Path)
	if statErr != nil || info.Size() > MaxQueryBytes || info.Size() != int64(MaxNewQueryTextBytes+1) {
		t.Fatalf("at the bound: file %v size %d; want %d bytes (<= %d)", statErr, info.Size(), MaxNewQueryTextBytes+1, MaxQueryBytes)
	}

	if _, body, readErr := ReadQuery(q.Path); readErr != nil || strings.TrimSpace(body) != at {
		t.Errorf("at the bound: reopen %d bytes, %v", len(body), readErr)
	}

	_, err = l.CreateNamedQuery(wb.Name, "over", at+"x")
	if !errors.Is(err, fsbound.ErrTooLarge) || !strings.Contains(err.Error(), "16 MiB") {
		t.Errorf("over the bound: %v", err)
	}

	if qs, _, _ := l.Queries(wb.Name); len(qs) != 1 {
		t.Errorf("queries after the refused create: %v", names(qs))
	}
}

func TestFreeUntitledName(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	// Non-existent folder returns Untitled-1 and creates nothing on disk.
	if got := l.FreeUntitledName("missing"); got != "Untitled-1" {
		t.Fatalf("missing folder = %q, want Untitled-1", got)
	}

	if l.WorkbookExists("missing") {
		t.Fatal("FreeUntitledName created missing folder")
	}

	wb, err := l.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if got := l.FreeUntitledName(wb.Name); got != "Untitled-1" {
		t.Fatalf("empty folder = %q, want Untitled-1", got)
	}

	q1, err := l.CreateQuery(wb.Name, "")
	if err != nil || q1.Name != "Untitled-1" {
		t.Fatalf("first create = %+v %v", q1, err)
	}

	if got := l.FreeUntitledName(wb.Name); got != "Untitled-2" {
		t.Fatalf("after Untitled-1 = %q, want Untitled-2", got)
	}

	// Gap handling: Untitled-1 and Untitled-3 exist -> returns Untitled-2.
	if _, err := l.CreateExactQuery(wb.Name, "Untitled-3", ""); err != nil {
		t.Fatalf("create Untitled-3: %v", err)
	}

	if got := l.FreeUntitledName(wb.Name); got != "Untitled-2" {
		t.Fatalf("with gap = %q, want Untitled-2", got)
	}

	// Custom extensions: Untitled-1.bql counts as taken.
	l.SetQueryExts([]string{".bql", ".sql"})

	if err := os.WriteFile(filepath.Join(wb.Path, "Untitled-2.bql"), []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := l.FreeUntitledName(wb.Name); got != "Untitled-4" {
		t.Fatalf("with .bql extension = %q, want Untitled-4", got)
	}
}

func TestCreateExactQuery(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := l.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// Plain name and typed extension.
	q, err := l.CreateExactQuery(wb.Name, "daily_sales", "SELECT 1")
	if err != nil || q.Name != "daily_sales" || filepath.Base(q.Path) != "daily_sales.sql" || q.DisplayTitle() != "daily_sales" {
		t.Fatalf("plain = %+v %v", q, err)
	}

	qExt, err := l.CreateExactQuery(wb.Name, "weekly.sql", "SELECT 2")
	if err != nil || qExt.Name != "weekly" || filepath.Base(qExt.Path) != "weekly.sql" {
		t.Fatalf("with ext = %+v %v", qExt, err)
	}

	// Duplicate plain name (with or without extension) fails with ErrExists and
	// leaves the original file untouched without creating -2.
	for _, dup := range []string{"daily_sales", "daily_sales.sql"} {
		if _, dupErr := l.CreateExactQuery(wb.Name, dup, "SELECT 99"); !errors.Is(dupErr, ErrExists) {
			t.Errorf("dup %q = %v, want ErrExists", dup, dupErr)
		}
	}

	if _, body, _ := ReadQuery(q.Path); strings.TrimSpace(body) != "SELECT 1" {
		t.Errorf("original file changed: %q", body)
	}

	// Custom display title with / and : sanitizes filename and persists title.
	custom1, err := l.CreateExactQuery(wb.Name, "Q4: Revenue / Margin", "SELECT 3")
	if err != nil || custom1.DisplayTitle() != "Q4: Revenue / Margin" {
		t.Fatalf("custom1 = %+v %v", custom1, err)
	}

	if strings.ContainsAny(filepath.Base(custom1.Path), "/:") {
		t.Errorf("custom filename kept invalid chars: %s", custom1.Path)
	}

	// Exact same custom display title fails with ErrExists.
	if _, dupErr := l.CreateExactQuery(wb.Name, "Q4: Revenue / Margin", "SELECT 4"); !errors.Is(dupErr, ErrExists) {
		t.Errorf("dup custom title = %v, want ErrExists", dupErr)
	}

	// Distinct custom display title with the same sanitized stem disambiguates the
	// filename while preserving both custom display titles (matching MoveQuery).
	custom2, err := l.CreateExactQuery(wb.Name, "Q4 / Revenue / Margin", "SELECT 5")
	if err != nil || custom2.DisplayTitle() != "Q4 / Revenue / Margin" || custom2.Path == custom1.Path {
		t.Fatalf("custom2 = %+v %v", custom2, err)
	}

	// Plain name matching custom1's sanitized stem fails with ErrExists.
	if _, dupErr := l.CreateExactQuery(wb.Name, custom1.Name, "SELECT 6"); !errors.Is(dupErr, ErrExists) {
		t.Errorf("plain name colliding with sanitized stem = %v, want ErrExists", dupErr)
	}

	// Blank / control-only names fail with ErrBadName.
	for _, bad := range []string{"", "   ", "\x00"} {
		if _, badErr := l.CreateExactQuery(wb.Name, bad, "SELECT 7"); !errors.Is(badErr, ErrBadName) {
			t.Errorf("bad %q = %v, want ErrBadName", bad, badErr)
		}
	}

	// Bound check: MaxNewQueryTextBytes succeeds; +1 byte fails wrapping ErrTooLarge.
	at := strings.Repeat("x", MaxNewQueryTextBytes)
	if _, overErr := l.CreateExactQuery(wb.Name, "over", at+"x"); !errors.Is(overErr, fsbound.ErrTooLarge) {
		t.Errorf("over bound = %v, want ErrTooLarge", overErr)
	}

	if _, atErr := l.CreateExactQuery(wb.Name, "at", at); atErr != nil {
		t.Errorf("at bound = %v", atErr)
	}

	if qs, _, _ := l.Queries(wb.Name); len(qs) != 5 {
		t.Errorf("queries = %v (want 5)", names(qs))
	}
}

func TestLibraryTraversalGuardsOnListCacheAndDuplicate(t *testing.T) {
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside")
	libDir := filepath.Join(parent, "lib")

	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libDir, 0o700); err != nil {
		t.Fatal(err)
	}

	secretPath := filepath.Join(outside, "secret.sql")
	if err := os.WriteFile(secretPath, []byte("SELECT 'secret';\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(libDir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitSQL := filepath.Join(libDir, ".git", "hidden.sql")
	if err := os.WriteFile(gitSQL, []byte("SELECT 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	l, err := OpenFolder(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	for _, bad := range []string{"../outside", ".git", "node_modules"} {
		if _, err := l.List(bad); !errors.Is(err, ErrBadName) {
			t.Errorf("List(%q) = %v, want ErrBadName", bad, err)
		}
		if _, _, err := l.CachedQueries(bad); !errors.Is(err, ErrBadName) {
			t.Errorf("CachedQueries(%q) = %v, want ErrBadName", bad, err)
		}
	}

	for _, badQ := range []Query{
		{Name: "secret", Path: secretPath, Workbook: ""},
		{Name: "secret", Path: secretPath, Workbook: "../outside"},
		{Name: "hidden", Path: gitSQL, Workbook: ".git"},
		{Name: "../escape", Path: filepath.Join(libDir, "ok.sql"), Workbook: ""},
	} {
		if _, err := l.DuplicateQuery(badQ); !errors.Is(err, ErrBadName) {
			t.Errorf("DuplicateQuery(%+v) = %v, want ErrBadName", badQ, err)
		}
	}
}

// TestLibrarySkipsSymlinkedQueries: the listings (the Queries tree,
// Telescope's walk, the ID scan) skip a symbolic link to a query file
// and to a folder, and Holds refuses both, while a plain query (the
// control) is listed and held. A path not created yet is held.
func TestLibrarySkipsSymlinkedQueries(t *testing.T) {
	l := findLib(t, map[string]string{"wb/a.sql": header("a")})
	outside := findLib(t, map[string]string{"x.sql": header("x"), "dir/y.sql": header("y")})
	wb := filepath.Join(l.Root, "wb")

	if err := os.Symlink(filepath.Join(outside.Root, "x.sql"), filepath.Join(wb, "link.sql")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(outside.Root, "dir"), filepath.Join(wb, "linkdir")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(outside.Root, "gone.sql"), filepath.Join(wb, "broken.sql")); err != nil {
		t.Fatal(err)
	}

	queryNames := func(qs []Query) []string {
		var out []string
		for _, q := range qs {
			out = append(out, q.Name)
		}

		slices.Sort(out)

		return out
	}

	listing, err := l.List("wb")
	if err != nil {
		t.Fatal(err)
	}

	var tree, walked []Query

	l.ReadTree(context.Background(), DefaultTreeLimits).WalkQueries(func(q Query) bool {
		tree = append(tree, q)

		return true
	})

	if _, err = l.WalkPickerQueries(context.Background(), func(q Query) { walked = append(walked, q) }); err != nil {
		t.Fatal(err)
	}

	scan, err := l.QueryIDs(context.Background(), DefaultFindLimits)
	if err != nil {
		t.Fatal(err)
	}

	for what, got := range map[string][]string{"List": queryNames(listing.Queries), "ReadTree": queryNames(tree), "WalkPickerQueries": queryNames(walked)} {
		if !slices.Equal(got, []string{"a"}) {
			t.Errorf("%s = %q, want only a", what, got)
		}
	}

	if !scan.IDs["a"] || len(scan.IDs) != 1 || scan.Truncated {
		t.Errorf("QueryIDs = %+v, want only a", scan)
	}

	for path, want := range map[string]bool{
		filepath.Join(wb, "a.sql"):               true,
		filepath.Join(wb, "new.sql"):             true,
		filepath.Join(wb, "link.sql"):            false,
		filepath.Join(wb, "linkdir", "y.sql"):    false,
		filepath.Join(outside.Root, "x.sql"):     false,
		filepath.Join(wb, "broken.sql"):          false,
		filepath.Join(wb, "linkdir", "made.sql"): false,
	} {
		if _, ok := l.Holds(path); ok != want {
			t.Errorf("Holds(%s) = %v, want %v", path, ok, want)
		}
	}
}

// TestMoveQueryStaysInLibrary: MoveQuery refuses a file outside the
// library and a symlinked query, leaving both as they were. A plain
// rename with its sidecar is the control.
func TestMoveQueryStaysInLibrary(t *testing.T) {
	l := findLib(t, map[string]string{"wb/a.sql": "SELECT 1\n", ".git/HEAD": "ref"})
	outside := findLib(t, map[string]string{"victim.sql": "SELECT 'victim'\n"})
	victim := filepath.Join(outside.Root, "victim.sql")

	if _, err := l.MoveQuery(Query{Name: "victim", Path: victim}, "wb", "moved"); !errors.Is(err, ErrBadName) {
		t.Errorf("MoveQuery(outside) = %v, want ErrBadName", err)
	}

	if b, err := os.ReadFile(victim); err != nil || string(b) != "SELECT 'victim'\n" {
		t.Errorf("outside file after MoveQuery: %q, %v", b, err)
	}

	link := filepath.Join(l.Root, "wb", "link.sql")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}

	if _, err := l.MoveQuery(Query{Name: "link", Path: link, Workbook: "wb"}, "wb", "renamed"); !errors.Is(err, ErrBadName) {
		t.Errorf("MoveQuery(link) = %v, want ErrBadName", err)
	}

	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link after MoveQuery: %v, %v", info, err)
	}

	a := filepath.Join(l.Root, "wb", "a.sql")
	if err := WriteSidecar(a, Sidecar{Chart: []byte(`{"kind":"bar"}`)}); err != nil {
		t.Fatal(err)
	}

	moved, err := l.MoveQuery(Query{Name: "a", Path: a, Workbook: "wb"}, "wb", "b")
	if err != nil || filepath.Base(moved.Path) != "b.sql" {
		t.Fatalf("control rename = %+v, %v", moved, err)
	}

	if _, ok, _ := ReadSidecar(moved.Path); !ok {
		t.Error("the sidecar did not move with the query")
	}
}

// TestLibraryHoldsUnderSymlinkedAncestor: a symbolic link above the
// library root (macOS's /var → /private/var) does not make its queries
// count as linked; Holds accepts them through either spelling of the
// root. A link below the root is still refused (control).
func TestLibraryHoldsUnderSymlinkedAncestor(t *testing.T) {
	realDir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")

	if err := os.Symlink(realDir, alias); err != nil {
		t.Fatal(err)
	}

	l := &Library{Name: "t", Root: filepath.Join(alias, "lib")}
	q := filepath.Join(l.Root, "wb", "a.sql")

	if err := os.MkdirAll(filepath.Dir(q), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(q, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{q, filepath.Join(realDir, "lib", "wb", "a.sql")} {
		if _, ok := l.Holds(path); !ok {
			t.Errorf("Holds(%s) = false under a symlinked ancestor of the root", path)
		}
	}

	link := filepath.Join(l.Root, "wb", "link.sql")
	if err := os.Symlink(q, link); err != nil {
		t.Fatal(err)
	}

	if _, ok := l.Holds(link); ok {
		t.Error("Holds accepted a link below the root")
	}
}

// Library.Queries refuses a workbook path that leaves the library's root,
// and a query with a stem of the longest sanitized length can be
// duplicated three times: each copy's name is cut to fit NAME_MAX.
func TestLibraryStaysInRootAndDuplicatesLongNames(t *testing.T) {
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

	qs, _, err := lib.Queries("../outside-secret")
	if err == nil && len(qs) > 0 {
		t.Errorf("Library.Queries(\"../outside-secret\") left the root %q and listed %q", lib.Root, qs[0].Path)
	}

	longTitle := strings.Repeat("a", maxSanitizedStemBytes)

	q, err := lib.CreateNamedQuery("", longTitle, "SELECT 1;\n")
	if err != nil {
		t.Fatalf("CreateNamedQuery(%d bytes): %v", len(longTitle), err)
	}

	for i := range 3 {
		if q, err = lib.DuplicateQuery(q); err != nil {
			t.Fatalf("DuplicateQuery #%d: %v", i+1, err)
		}
	}
}

// Renaming a folder onto a name whose old sidecar folder is still there
// (the folder was removed outside bqui) keeps the moved queries' sidecars.
func TestRenameDirKeepsSidecarsOverOrphanedDest(t *testing.T) {
	libDir := t.TempDir()

	lib, err := OpenFolder(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	// "finance" had rev.sql with a sidecar, then was removed in Finder or git.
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

	// drafts/q1.sql with a sidecar, then drafts renamed to finance in bqui.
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
		t.Errorf("after RenameDir q1.sql's sidecar exists=%v, styles=%s; want the moved one (left at %s?)",
			exists, string(sc.Styles), SidecarPath(q1.Path))
	}
}

// DuplicateQuery refuses a file or folder symbolic link that leads out of
// the library, and a body of blank lines alone round-trips through
// WriteQuery and ReadQuery.
func TestDuplicateQueryRefusesSymlinksAndKeepsBlankBody(t *testing.T) {
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.sql")

	if err := os.WriteFile(secretPath, []byte("SELECT 'SECRET';\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()

	lib, err := OpenLibrary(root, "wb")
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	symFile := filepath.Join(root, "wb", "leak.sql")
	if serr := os.Symlink(secretPath, symFile); serr != nil {
		t.Fatal(serr)
	}

	if _, derr := lib.DuplicateQuery(Query{Name: "leak", Workbook: "wb", Path: symFile}); derr == nil {
		t.Errorf("DuplicateQuery followed the file link %s -> %s out of the root", symFile, secretPath)
	}

	symDir := filepath.Join(root, "wb", "linkdir")
	if serr := os.Symlink(outside, symDir); serr != nil {
		t.Fatal(serr)
	}

	if _, derr := lib.DuplicateQuery(Query{Name: "secret", Workbook: "wb/linkdir", Path: filepath.Join(symDir, "secret.sql")}); derr == nil {
		t.Errorf("DuplicateQuery followed the folder link %s -> %s out of the root", symDir, outside)
	}

	p := filepath.Join(t.TempDir(), "blanks.sql")
	if werr := WriteQuery(SavedQuery{Path: p, ID: "id-1"}, "\n\n"); werr != nil {
		t.Fatal(werr)
	}

	if _, got, rerr := ReadQuery(p); rerr != nil || got != "\n\n" {
		t.Errorf("WriteQuery/ReadQuery of blank lines = %q, %v; want %q", got, rerr, "\n\n")
	}
}

// RenameDir onto a name whose sidecar folder is left over clears that
// folder first (empty subfolders, .DS_Store and old sidecars included),
// and an empty folder at the moved sidecar's own path does not stop it.
func TestRenameDirClearsOrphanedSidecarFolder(t *testing.T) {
	root := t.TempDir()

	lib, err := OpenLibrary(root, "wb1")
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	if merr := os.MkdirAll(filepath.Join(root, "wb1", "sub"), 0o700); merr != nil {
		t.Fatal(merr)
	}

	q, err := lib.CreateQuery("wb1/sub", "SELECT 1;\n")
	if err != nil {
		t.Fatal(err)
	}

	if werr := WriteSidecar(q.Path, Sidecar{Styles: json.RawMessage(`{"v":1}`)}); werr != nil {
		t.Fatal(werr)
	}

	orphanDir := filepath.Join(lib.Root, BquiMetaSubdir, QueriesMetaSubdir, "wb2")
	if merr := os.MkdirAll(filepath.Join(orphanDir, "sub", "deeper"), 0o700); merr != nil {
		t.Fatal(merr)
	}

	if werr := os.WriteFile(filepath.Join(orphanDir, ".DS_Store"), []byte("junk"), 0o600); werr != nil {
		t.Fatal(werr)
	}

	if werr := os.WriteFile(filepath.Join(orphanDir, "old.json"), []byte(`{"v":1}`), 0o600); werr != nil {
		t.Fatal(werr)
	}

	if _, rerr := lib.RenameDir("wb1", "wb2"); rerr != nil {
		t.Fatalf("RenameDir(wb1 -> wb2) over a left-over sidecar folder: %v", rerr)
	}

	movedQ := filepath.Join(lib.Root, "wb2", "sub", filepath.Base(q.Path))
	if _, exists, rerr := ReadSidecar(movedQ); rerr != nil || !exists {
		t.Errorf("ReadSidecar(%s) = (%v, %v), want exists=true", movedQ, exists, rerr)
	}

	if _, serr := os.Stat(filepath.Join(orphanDir, "sub", "deeper")); !os.IsNotExist(serr) {
		t.Errorf("the left-over sub/deeper stayed in the sidecar folder")
	}

	if _, serr := os.Stat(filepath.Join(orphanDir, ".DS_Store")); !os.IsNotExist(serr) {
		t.Errorf("the left-over .DS_Store stayed in the sidecar folder")
	}

	if merr := os.MkdirAll(filepath.Join(lib.Root, BquiMetaSubdir, QueriesMetaSubdir, "wb3", "sub", filepath.Base(SidecarPath(movedQ))), 0o700); merr != nil {
		t.Fatal(merr)
	}

	if _, rerr := lib.RenameDir("wb2", "wb3"); rerr != nil {
		t.Errorf("RenameDir(wb2 -> wb3) with an empty folder at the sidecar's path: %v", rerr)
	}
}
