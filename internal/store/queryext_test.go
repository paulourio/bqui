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
)

func treeFiles(t *testing.T, l *Library) []string {
	t.Helper()

	tree := l.ReadTree(context.Background(), DefaultTreeLimits)
	if tree.Err != nil {
		t.Fatal(tree.Err)
	}

	var out []string

	tree.WalkQueries(func(q Query) bool {
		rel, _ := filepath.Rel(l.Root, q.Path)
		out = append(out, filepath.ToSlash(rel)+"="+q.Name)

		return true
	})

	slices.Sort(out)

	return out
}

// Every reader of the tree lists the files with the library's extensions,
// and only those: the folder listing, the tree, the picker walk, Find, the
// content search and the ID scan.
func TestQueryExtsListing(t *testing.T) {
	l := findLib(t, map[string]string{
		"a.sql":          "SELECT 1",
		"b.bql":          "SELECT 2",
		"notes.txt":      "x",
		".hidden.bql":    "x",
		".bql":           "x",
		"only-bql/c.bql": "/* bqui\nid = \"c-id\"\n*/\nSELECT 3",
		"only-txt/d.txt": "x",
		"upper/E.BQL":    "x",
	})

	want := []string{"a.sql=a", "b.bql=b", "only-bql/c.bql=c"}
	if got := treeFiles(t, l); !slices.Equal(got, want) {
		t.Fatalf("default tree = %v, want %v", got, want)
	}

	if ls, err := l.List(""); err != nil || len(ls.Queries) != 2 {
		t.Fatalf("List root = %v, %v", names(ls.Queries), err)
	}

	var picked []string
	if _, err := l.WalkPickerQueries(context.Background(), func(q Query) { picked = append(picked, q.Name) }); err != nil {
		t.Fatal(err)
	}

	if slices.Sort(picked); !slices.Equal(picked, []string{"a", "b", "c"}) {
		t.Errorf("picker = %v", picked)
	}

	if q, ok := l.Find(filepath.Join(l.Root, "only-bql", "c.bql")); !ok || q.Name != "c" || q.Workbook != "only-bql" {
		t.Errorf("Find(c.bql) = %+v, %v", q, ok)
	}

	if _, ok := l.Find(filepath.Join(l.Root, "notes.txt")); ok {
		t.Error("Find(notes.txt) found a query")
	}

	if res := find(t, l, DefaultFindLimits, "", 0, "SELECT 2"); !res.Found || res.Query.Name != "b" {
		t.Errorf("FindQuery(SELECT 2) = %+v", res)
	}

	if scan, err := l.QueryIDs(context.Background(), DefaultFindLimits); err != nil || !scan.IDs["c-id"] {
		t.Errorf("QueryIDs = %+v, %v", scan, err)
	}

	// Narrowing the list drops .sql files and folders left without queries.
	if changed, err := l.SetQueryExts([]string{".bql"}); err != nil || !changed {
		t.Fatalf("SetQueryExts(.bql) = %v, %v", changed, err)
	}

	if got, want := treeFiles(t, l), []string{"b.bql=b", "only-bql/c.bql=c"}; !slices.Equal(got, want) {
		t.Errorf(".bql tree = %v, want %v", got, want)
	}

	if _, ok := l.Find(filepath.Join(l.Root, "a.sql")); ok {
		t.Error("Find(a.sql) found a query once .sql left the list")
	}

	// Matching is case-sensitive, as the list is written.
	if _, err := l.SetQueryExts([]string{".BQL", ".txt"}); err != nil {
		t.Fatal(err)
	}

	if got, want := treeFiles(t, l), []string{"notes.txt=notes", "only-txt/d.txt=d", "upper/E.BQL=E"}; !slices.Equal(got, want) {
		t.Errorf(".BQL, .txt tree = %v, want %v", got, want)
	}

	if changed, _ := l.SetQueryExts([]string{"BQL", ".txt"}); changed {
		t.Error("the same list, once normalized, reported a change")
	}

	if _, err := l.SetQueryExts(nil); err == nil {
		t.Error("an empty list was accepted")
	}

	if got := l.QueryExts(); !slices.Equal(got, []string{".BQL", ".txt"}) {
		t.Errorf("a rejected list replaced the current one: %v", got)
	}
}

// A new query takes the first extension and a stem free under every
// extension; a renamed, moved or copied query keeps its own extension and
// carries its sidecar, which never collides with a sibling's.
func TestQueryExtsCreateRenameDuplicate(t *testing.T) {
	l := findLib(t, map[string]string{"top.sql": "SELECT 1", ".git/HEAD": "ref"})

	if _, err := l.SetQueryExts([]string{".bql", ".sql"}); err != nil {
		t.Fatal(err)
	}

	untitled, err := l.CreateQuery("", "SELECT 2")
	if err != nil || filepath.Base(untitled.Path) != "Untitled-1.bql" {
		t.Fatalf("CreateQuery = %+v, %v", untitled, err)
	}

	// top.sql holds the stem "top", so the new .bql query takes top-2.
	top2, err := l.CreateNamedQuery("", "top", "SELECT 3")
	if err != nil || filepath.Base(top2.Path) != "top-2.bql" {
		t.Fatalf("CreateNamedQuery(top) = %+v, %v", top2, err)
	}

	if p := l.NewQueryPath("wb", "x"); p != filepath.Join(l.Root, "wb", "x.bql") {
		t.Errorf("NewQueryPath = %s", p)
	}

	// Sidecars: a .sql query's stays <stem>.json; any other is named after
	// the whole file, so top.sql and top.bql would not share one.
	sqlSide := SidecarPath(filepath.Join(l.Root, "top.sql"))
	bqlSide := SidecarPath(filepath.Join(l.Root, "top.bql"))

	if filepath.Base(sqlSide) != "top.json" || filepath.Base(bqlSide) != "top.bql.json" {
		t.Errorf("sidecars = %s, %s", sqlSide, bqlSide)
	}

	if b := filepath.Base(LegacySidecarPath(filepath.Join(l.Root, "top.bql"))); b != "top.bql.bqui.json" {
		t.Errorf("legacy sidecar = %s", b)
	}

	chart := json.RawMessage(`{"kind":"bar"}`)
	if err = WriteSidecar(top2.Path, Sidecar{Chart: chart}); err != nil {
		t.Fatal(err)
	}

	// Renaming keeps .bql; a typed extension is dropped, not doubled.
	renamed, err := l.MoveQuery(top2, "", "revenue.bql")
	if err != nil || filepath.Base(renamed.Path) != "revenue.bql" || renamed.Name != "revenue" {
		t.Fatalf("rename = %+v, %v", renamed, err)
	}

	if sc, ok, rerr := ReadSidecar(renamed.Path); rerr != nil || !ok || string(sc.Chart) != string(chart) {
		t.Errorf("sidecar after rename = %+v, %v, %v", sc, ok, rerr)
	}

	// A .sql query keeps .sql even though new queries take .bql, and a
	// typed .bql is dropped from its name too.
	top, _ := l.Find(filepath.Join(l.Root, "top.sql"))

	sqlRenamed, err := l.MoveQuery(top, "", "costs.bql")
	if err != nil || filepath.Base(sqlRenamed.Path) != "costs.sql" {
		t.Fatalf("rename top.sql = %+v, %v", sqlRenamed, err)
	}

	// A rename onto a stem another extension holds is refused.
	if _, err = l.MoveQuery(renamed, "", "costs"); err == nil {
		t.Error("renaming revenue.bql to costs beside costs.sql succeeded")
	}

	dup, err := l.DuplicateQuery(renamed)
	if err != nil || filepath.Base(dup.Path) != "revenue copy.bql" {
		t.Fatalf("DuplicateQuery = %+v, %v", dup, err)
	}

	if sc, ok, _ := ReadSidecar(dup.Path); !ok || string(sc.Chart) != string(chart) {
		t.Errorf("duplicate's sidecar = %+v, %v", sc, ok)
	}

	// Once .bql leaves the list, a rename of a .bql query still keeps it.
	if _, err = l.SetQueryExts([]string{".sql"}); err != nil {
		t.Fatal(err)
	}

	kept, err := l.MoveQuery(renamed, "", "kept")
	if err != nil || filepath.Base(kept.Path) != "kept.bql" {
		t.Errorf("rename after .bql left the list = %+v, %v", kept, err)
	}
}

func TestFolderHasNonQueryFilesUsesExts(t *testing.T) {
	l := findLib(t, map[string]string{"wb/a.sql": "x", "wb/b.bql": "x", "wb/old.bqui.json": "{}"})
	dir := filepath.Join(l.Root, "wb")

	if has, _, err := l.FolderHasNonQueryFiles(dir); err != nil || has {
		t.Errorf("default list: has other = %v, %v", has, err)
	}

	if _, err := l.SetQueryExts([]string{".sql"}); err != nil {
		t.Fatal(err)
	}

	if has, _, err := l.FolderHasNonQueryFiles(dir); err != nil || !has {
		t.Errorf(".sql only: the .bql file must count as other, got %v, %v", has, err)
	}
}

func TestCheckQueryExtsBounds(t *testing.T) {
	got, err := CheckQueryExts([]string{" bql ", ".sql", ".bql", ".bq.sql"})
	if err != nil || !slices.Equal(got, []string{".bql", ".sql", ".bq.sql"}) {
		t.Errorf("normalized = %v, %v", got, err)
	}

	maxExt := "." + strings.Repeat("x", MaxQueryExtBytes-1)
	if _, err := CheckQueryExts([]string{maxExt}); err != nil {
		t.Errorf("an extension of %d bytes: %v", MaxQueryExtBytes, err)
	}

	if _, err := CheckQueryExts([]string{maxExt + "x"}); err == nil {
		t.Errorf("an extension over %d bytes was accepted", MaxQueryExtBytes)
	}

	many := make([]string, MaxQueryExts)
	for i := range many {
		many[i] = "." + string(rune('a'+i))
	}

	if _, err := CheckQueryExts(many); err != nil {
		t.Errorf("%d extensions: %v", MaxQueryExts, err)
	}

	if _, err := CheckQueryExts(append(slices.Clone(many), ".zz")); err == nil {
		t.Errorf("%d extensions were accepted", MaxQueryExts+1)
	}

	for _, bad := range []string{"", ".", "..", ".sql.", ".a..b", ".s q", "./x", `.a\b`, ".a:b", ".a*"} {
		if _, err := CheckQueryExts([]string{bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// The first launch of an empty managed library creates its query with the
// first extension.
func TestEnsureStartedUsesFirstExt(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = l.SetQueryExts([]string{".bql"}); err != nil {
		t.Fatal(err)
	}

	q, err := l.EnsureStarted("SELECT 1", time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC))
	if err != nil || filepath.Ext(q.Path) != ".bql" {
		t.Fatalf("EnsureStarted = %+v, %v", q, err)
	}

	if _, err := os.Stat(q.Path); err != nil {
		t.Fatal(err)
	}
}

// A custom title is compared with the stem the library's extensions give,
// not with filepath.Ext's: on a.bq.sql under [".bq.sql"] the stem is "a",
// so the title "a.bq" is a real title that tree.json reads and moves keep.
// The control is a .sql library, where a title equal to the stem shows as
// the plain name and a different one as the title.
func TestTreeMetaTitleUsesQueryExtStem(t *testing.T) {
	dir := t.TempDir()

	l, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = l.SetQueryExts([]string{".bq.sql"}); err != nil {
		t.Fatal(err)
	}

	q, err := l.CreateNamedQuery("", "a", "SELECT 1\n")
	if err != nil || filepath.Base(q.Path) != "a.bq.sql" || q.Name != "a" {
		t.Fatalf("CreateNamedQuery = %s (%s), %v; want a.bq.sql named a", q.Path, q.Name, err)
	}

	if err = WriteTreeMeta(dir, TreeMeta{Titles: map[string]string{"a.bq.sql": "a.bq"}}); err != nil {
		t.Fatal(err)
	}

	m, _, err := ReadTreeMeta(dir)
	if err != nil || m.TitleOf("a.bq.sql") != "a.bq" {
		t.Fatalf("ReadTreeMeta titles = %v, %v; want a.bq.sql titled a.bq", m.Titles, err)
	}

	l.Invalidate()

	qs, _, err := l.Queries("")
	if err != nil || len(qs) != 1 || qs[0].DisplayTitle() != "a.bq" {
		t.Fatalf("Queries = %+v, %v; want one query titled a.bq", qs, err)
	}

	// A move keeps the title for the caller to settle against the new stem.
	moved := TreeMeta{Titles: map[string]string{"x/a.bq.sql": "a.bq"}}
	if !moved.MoveEntry("x/a.bq.sql", "y/a.bq.sql", false) || moved.TitleOf("y/a.bq.sql") != "a.bq" {
		t.Errorf("MoveEntry titles = %v, want y/a.bq.sql titled a.bq", moved.Titles)
	}

	// Control: a .sql library.
	dir2 := t.TempDir()

	l2, err := OpenFolder(dir2)
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"a", "b"} {
		if _, err = l2.CreateNamedQuery("", name, "SELECT 1\n"); err != nil {
			t.Fatal(err)
		}
	}

	if err = WriteTreeMeta(dir2, TreeMeta{Titles: map[string]string{"a.sql": "a", "b.sql": "Bee"}}); err != nil {
		t.Fatal(err)
	}

	l2.Invalidate()

	qs, _, err = l2.Queries("")
	if err != nil || len(qs) != 2 {
		t.Fatalf(".sql Queries = %+v, %v", qs, err)
	}

	for _, q := range qs {
		want := map[string]string{"a": "a", "b": "Bee"}[q.Name]
		if q.DisplayTitle() != want {
			t.Errorf(".sql query %s titled %q, want %q", q.Name, q.DisplayTitle(), want)
		}
	}

	// Renaming b back to its stem's name drops the stored title.
	b := qs[slices.IndexFunc(qs, func(q Query) bool { return q.Name == "b" })]
	if _, err = l2.MoveQuery(b, "", "b"); err != nil {
		t.Fatal(err)
	}

	if m, _, err = ReadTreeMeta(dir2); err != nil || m.TitleOf("b.sql") != "" {
		t.Errorf("after renaming b to b, titles = %v, %v; want none for b.sql", m.Titles, err)
	}
}

// A new or renamed non-.sql query does not take a name whose pre-extension
// sidecar is an orphan (report.bql would read report.bqui.json or the
// anchor's queries/report.json as its own): it gets the next free name, or
// ErrExists where the name must be exact. The controls are the same name
// once the orphan is gone, and a .sql library, which already treated those
// files as its own sidecars.
func TestNewQuerySkipsOrphanPreExtSidecar(t *testing.T) {
	const stale = `{"v":1,"styles":{"v":1,"columns":[]}}`

	for _, orphan := range []string{"legacy", "anchor"} {
		t.Run(orphan, func(t *testing.T) {
			dir := t.TempDir()

			l, err := OpenFolder(dir)
			if err != nil {
				t.Fatal(err)
			}

			if _, err = l.SetQueryExts([]string{".bql"}); err != nil {
				t.Fatal(err)
			}

			sql := filepath.Join(dir, "report.sql")

			orphanPath := SidecarPath(sql)
			if orphan == "legacy" {
				orphanPath = LegacySidecarPath(sql)
			}

			writeFileT(t, orphanPath, stale)

			q, err := l.CreateNamedQuery("", "report", "SELECT 1\n")
			if err != nil {
				t.Fatal(err)
			}

			if filepath.Base(q.Path) != "report-2.bql" {
				t.Errorf("CreateNamedQuery = %s, want report-2.bql", filepath.Base(q.Path))
			}

			if _, exists, rerr := ReadSidecar(q.Path); exists || rerr != nil {
				t.Errorf("the new query reads a sidecar (%v, %v), want none", exists, rerr)
			}

			if _, err = l.CreateExactQuery("", "report", "SELECT 1\n"); !errors.Is(err, ErrExists) {
				t.Errorf("CreateExactQuery(report) = %v, want ErrExists", err)
			}

			if _, err = l.MoveQuery(q, "", "report"); !errors.Is(err, ErrExists) {
				t.Errorf("MoveQuery(report-2, report) = %v, want ErrExists", err)
			}

			// Control: the name is free once the orphan is gone.
			if err = os.Remove(orphanPath); err != nil {
				t.Fatal(err)
			}

			if moved, err := l.MoveQuery(q, "", "report"); err != nil || filepath.Base(moved.Path) != "report.bql" {
				t.Errorf("without the orphan, MoveQuery = %s, %v; want report.bql", moved.Path, err)
			}
		})
	}

	t.Run("sql", func(t *testing.T) {
		dir := t.TempDir()

		l, err := OpenFolder(dir)
		if err != nil {
			t.Fatal(err)
		}

		writeFileT(t, filepath.Join(dir, "report.bqui.json"), stale)

		q, err := l.CreateNamedQuery("", "report", "SELECT 1\n")
		if err != nil || filepath.Base(q.Path) != "report-2.sql" {
			t.Errorf("CreateNamedQuery = %s, %v; want report-2.sql", q.Path, err)
		}

		q, err = l.CreateNamedQuery("", "other", "SELECT 1\n")
		if err != nil || filepath.Base(q.Path) != "other.sql" {
			t.Errorf("CreateNamedQuery = %s, %v; want other.sql", q.Path, err)
		}
	})
}

// giveID writes a header ID into the query file at path and returns it.
func giveID(t *testing.T, path string) string {
	t.Helper()

	meta, body, err := ReadQuery(path)
	if err != nil {
		t.Fatal(err)
	}

	meta.ID = NewID()
	if err = WriteQuery(meta, body); err != nil {
		t.Fatal(err)
	}

	return meta.ID
}

// A query file without a title in its header gets the name the tree shows
// as its default title, cut by the library's query extensions (a.bq.sql is
// "a" under [".bq.sql"]), and saving that title does not write it into the
// header. The control is a .sql library, where both rules agree.
func TestQueryHeaderDefaultTitleUsesQueryExts(t *testing.T) {
	for _, c := range []struct {
		name, ext, title string
		exts             []string
	}{
		{"bq.sql", ".bq.sql", "a", []string{".bq.sql"}},
		{"sql", ".sql", "a", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()

			l, err := OpenFolder(dir)
			if err != nil {
				t.Fatal(err)
			}

			if c.exts != nil {
				if _, err = l.SetQueryExts(c.exts); err != nil {
					t.Fatal(err)
				}
			}

			q, err := l.CreateNamedQuery("", "a", "SELECT 1\n")
			if err != nil || filepath.Base(q.Path) != "a"+c.ext {
				t.Fatalf("CreateNamedQuery = %s, %v; want a%s", q.Path, err, c.ext)
			}

			meta, body, err := l.ReadQuery(q.Path)
			if err != nil || meta.Title != c.title || meta.Title != q.DisplayTitle() {
				t.Fatalf("ReadQuery title %q (tree %q), %v; want %q", meta.Title, q.DisplayTitle(), err, c.title)
			}

			// The tab saves the title it shows, the tree's name.
			meta.Project = "p"
			if err = l.WriteQuery(meta, body); err != nil {
				t.Fatal(err)
			}

			raw, err := os.ReadFile(q.Path)
			if err != nil {
				t.Fatal(err)
			}

			if strings.Contains(string(raw), "title") || !strings.Contains(string(raw), `project = "p"`) {
				t.Errorf("saved file:\n%s\nwant a header with the project and no title", raw)
			}

			// A real title is kept.
			meta.Title = "Revenue"
			if err = l.WriteQuery(meta, body); err != nil {
				t.Fatal(err)
			}

			if got, _, err := l.ReadQuery(q.Path); err != nil || got.Title != "Revenue" {
				t.Errorf("custom title read back as %q, %v", got.Title, err)
			}
		})
	}
}
