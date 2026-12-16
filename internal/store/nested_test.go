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

func TestGitAnchorAndWorktreeFallback(t *testing.T) {
	tmp := t.TempDir()

	// 1. Standard .git directory above an opened subfolder.
	repo := filepath.Join(tmp, "repo")
	sub := filepath.Join(repo, "analytics", "queries")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	canonRepo, err := CanonicalDir(repo)
	if err != nil {
		t.Fatal(err)
	}

	l, err := OpenFolder(sub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)

	if l.Anchor() != canonRepo {
		t.Fatalf("subfolder Anchor = %q, want git root %q", l.Anchor(), canonRepo)
	}

	// Opening an empty arbitrary folder writes zero files into it or .bqlang/.
	if q, eerr := l.EnsureStarted("SELECT 1", time.Now()); eerr != nil || q.Path != "" {
		t.Fatalf("EnsureStarted on empty OpenFolder = %+v, %v; want empty", q, eerr)
	}
	if pathExists(filepath.Join(canonRepo, ".bqlang")) {
		t.Fatal("browsing an empty repo created .bqlang")
	}

	// 2. Git worktree (.git regular file) also anchors at the worktree root.
	wt := filepath.Join(tmp, "wt")
	if err = os.MkdirAll(filepath.Join(wt, "models"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /somewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	canonWT, _ := CanonicalDir(wt)
	if got := MetadataAnchor(filepath.Join(wt, "models")); got != canonWT {
		t.Fatalf("worktree anchor = %q, want %q", got, canonWT)
	}

	// 3. Ownership guard: a .git owned by another UID is ignored, falling back to root.
	savedOwner := anchorOwnerOf
	anchorOwnerOf = func(p string) (uint32, bool) {
		if p == canonRepo {
			return anchorCurrentUID() + 1, true
		}
		return anchorCurrentUID(), true
	}
	t.Cleanup(func() { anchorOwnerOf = savedOwner })

	canonSub, _ := CanonicalDir(sub)
	if got, ok := GitAnchor(canonSub); ok {
		t.Fatalf("foreign-owned .git accepted: %q", got)
	}

	// 4. Symlinked folder path resolves to the same canonical root and AnchorStore.
	link := filepath.Join(tmp, "sub-link")
	if err = os.Symlink(sub, link); err != nil {
		t.Fatal(err)
	}
	l2, err := OpenFolder(link)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l2.Close)

	if l2.Root != canonSub {
		t.Fatalf("symlinked OpenFolder Root = %q, want %q", l2.Root, canonSub)
	}
}

func TestSanitizeQueryStemAndCustomTitles(t *testing.T) {
	cases := []struct {
		in         string
		wantTitle  string
		wantStem   string
		wantCustom bool
		wantErr    bool
	}{
		{"", "", "", false, true},
		{"   \t\n ", "", "", false, true},
		{"Revenue by month", "Revenue by month", "Revenue by month", false, false},
		{"top words.sql", "top words", "top words", false, false},
		{"Q4: Revenue / Margin (USD)", "Q4: Revenue / Margin (USD)", "Q4 - Revenue - Margin (USD)", true, false},
		{".hidden query", ".hidden query", "hidden query", true, false},
		{"...", "...", "query", true, false},
		{"a // : \\ b", "a // : \\ b", "a - b", true, false},
	}

	for _, tc := range cases {
		title, stem, custom, err := SanitizeQueryStem(tc.in)
		if tc.wantErr {
			if !errors.Is(err, ErrBadName) {
				t.Errorf("SanitizeQueryStem(%q) err = %v, want ErrBadName", tc.in, err)
			}
			continue
		}
		if err != nil || title != tc.wantTitle || stem != tc.wantStem || custom != tc.wantCustom {
			t.Errorf("SanitizeQueryStem(%q) = (%q, %q, %v, %v), want (%q, %q, %v, nil)",
				tc.in, title, stem, custom, err, tc.wantTitle, tc.wantStem, tc.wantCustom)
		}
		if verr := ValidName(stem); verr != nil {
			t.Errorf("sanitized stem %q fails ValidName: %v", stem, verr)
		}
	}

	// End-to-end in a git-anchored library: two colliding sanitized stems stay
	// distinct on disk while keeping their exact display titles, and renaming
	// back to a plain name cleans up tree.json.
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	l, err := OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)

	q1, err := l.CreateNamedQuery("", "Q4: Revenue", "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	q2, err := l.CreateNamedQuery("", "Q4 / Revenue", "SELECT 2")
	if err != nil {
		t.Fatal(err)
	}

	if q1.Name != "Q4 - Revenue" || q1.DisplayTitle() != "Q4: Revenue" {
		t.Fatalf("q1 = %+v", q1)
	}
	if q2.Name != "Q4 - Revenue-2" || q2.DisplayTitle() != "Q4 / Revenue" {
		t.Fatalf("q2 = %+v", q2)
	}

	// Duplicate display title in the same folder is rejected with ErrExists.
	if _, merr := l.MoveQuery(q2, "", "Q4: Revenue"); !errors.Is(merr, ErrExists) {
		t.Errorf("duplicate display title err = %v, want ErrExists", merr)
	}

	// Editing q1's custom title to another title sharing the same sanitized stem
	// keeps its existing filename on disk without suffixing -2.
	q1Edited, err := l.MoveQuery(q1, "", "Q4 \\ Revenue")
	if err != nil || q1Edited.Name != "Q4 - Revenue" || q1Edited.DisplayTitle() != "Q4 \\ Revenue" {
		t.Fatalf("q1Edited = %+v, %v", q1Edited, err)
	}

	// Duplicating a custom-titled query duplicates its custom title too.
	dup, err := l.DuplicateQuery(q1Edited)
	if err != nil || dup.DisplayTitle() != "Q4 \\ Revenue copy" {
		t.Fatalf("dup = %+v, %v", dup, err)
	}

	// Renaming all custom-titled queries back to plain filenames removes tree.json.
	for _, item := range []struct {
		q    Query
		name string
	}{{q1Edited, "plain-1"}, {q2, "plain-2"}, {dup, "plain-3"}} {
		if _, err = l.MoveQuery(item.q, "", item.name); err != nil {
			t.Fatal(err)
		}
	}

	if pathExists(TreeMetaPath(l.Anchor())) {
		t.Error("tree.json remained on disk after all custom titles and orders were cleared")
	}
}

func TestReadTreePruningOrderingAndMoves(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		"root.sql":                       "SELECT 0",
		"empty-only/readme.md":           "# docs",
		"empty-nested/a/b/code.py":       "print(1)",
		"dbt_packages/pkg/m.sql":         "SELECT 99",
		"node_modules/pkg/m.sql":         "SELECT 99",
		"models/staging/billing/inv.sql": "SELECT 1",
		"models/marts/rev.sql":           "SELECT 2",
		"models/marts/cost.sql":          "SELECT 3",
	}
	for rel, body := range files {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(repo, "truly-empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	l, err := OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)

	tree := l.ReadTree(context.Background(), DefaultTreeLimits)
	if tree.Err != nil || tree.HitEntryLimit || tree.HitDepthLimit {
		t.Fatalf("ReadTree = %+v", tree)
	}

	// Only "models" survives at root (empty-only, empty-nested, truly-empty,
	// dbt_packages, node_modules, .git are all pruned/skipped), plus root.sql.
	if len(tree.Dirs) != 1 || tree.Dirs[0].RelDir != "models" {
		t.Fatalf("root dirs = %+v, want [models]", tree.Dirs)
	}
	if len(tree.Queries) != 1 || tree.Queries[0].Name != "root" || tree.Queries[0].Workbook != "" {
		t.Fatalf("root queries = %+v, want [root]", tree.Queries)
	}

	// Default order at root: folders first (models), then queries (root.sql).
	if len(tree.Children) != 2 || !tree.Children[0].IsDir || tree.Children[1].IsDir {
		t.Fatalf("default root children = %+v", tree.Children)
	}

	// Reorder root so root.sql comes BEFORE models, and reorder models/marts.
	if err = l.Reorder("", []string{"root.sql", "models"}); err != nil {
		t.Fatal(err)
	}
	if err = l.Reorder("models/marts", []string{"rev.sql", "cost.sql"}); err != nil {
		t.Fatal(err)
	}

	tree = l.ReadTree(context.Background(), DefaultTreeLimits)
	if len(tree.Children) != 2 || tree.Children[0].IsDir || !tree.Children[1].IsDir {
		t.Fatalf("reordered root children = %+v", tree.Children)
	}

	// CachedQueries (⌘1–⌘9) reflects the custom order in models/marts.
	qs, _, err := l.CachedQueries("models/marts")
	if err != nil || len(qs) != 2 || qs[0].Name != "rev" || qs[1].Name != "cost" {
		t.Fatalf("CachedQueries(models/marts) = %v, %v", names(qs), err)
	}

	// Attach sidecar to models/marts/rev.sql, then MoveDir models/marts -> archive/marts.
	writeSidecarT(t, qs[0].Path, Sidecar{Chart: json.RawMessage(`{"v":1,"type":"bar"}`)})
	if _, err = l.CreateDir("archive"); err != nil {
		t.Fatal(err)
	}
	movedDir, err := l.MoveDir("models/marts", "archive")
	if err != nil || movedDir.Name != "archive/marts" {
		t.Fatalf("MoveDir = %+v, %v", movedDir, err)
	}

	// Both custom order and sidecar followed archive/marts!
	movedQs, _, err := l.Queries("archive/marts")
	if err != nil || len(movedQs) != 2 || movedQs[0].Name != "rev" || movedQs[1].Name != "cost" {
		t.Fatalf("Queries(archive/marts) = %v, %v", names(movedQs), err)
	}
	if sc, exists, rerr := ReadSidecar(movedQs[0].Path); rerr != nil || !exists || !strings.Contains(string(sc.Chart), "bar") {
		t.Fatalf("sidecar after MoveDir = %+v, exists=%v, err=%v", sc, exists, rerr)
	}

	// FolderHasNonQueryFiles detects non-query files in empty-nested vs pure-SQL archive.
	if has, _, ferr := l.FolderHasNonQueryFiles(filepath.Join(repo, "empty-nested")); ferr != nil || !has {
		t.Errorf("FolderHasNonQueryFiles(empty-nested) = %v, %v; want true", has, ferr)
	}
	if has, _, ferr := l.FolderHasNonQueryFiles(filepath.Join(repo, "archive")); ferr != nil || has {
		t.Errorf("FolderHasNonQueryFiles(archive) = %v, %v; want false", has, ferr)
	}
}

func TestLegacySidecarMigrationOnWrite(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	wb := filepath.Join(repo, "wb")
	if err := os.MkdirAll(wb, 0o755); err != nil {
		t.Fatal(err)
	}
	q := filepath.Join(wb, "legacy.sql")
	if err := os.WriteFile(q, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Write a legacy .bqui.json beside the .sql file.
	legPath := LegacySidecarPath(q)
	if err := os.WriteFile(legPath, []byte(`{"v":1,"chart":{"v":1,"type":"line"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// ReadSidecar reads the legacy file without creating .bqlang/.
	sc, exists, err := ReadSidecar(q)
	if err != nil || !exists || !strings.Contains(string(sc.Chart), "line") {
		t.Fatalf("ReadSidecar legacy = %+v, %v, %v", sc, exists, err)
	}
	if pathExists(filepath.Join(repo, ".bqlang")) {
		t.Fatal("ReadSidecar created .bqlang on read")
	}

	// Writing migrates to <repo>/.bqlang/bqui/queries/wb/legacy.json and deletes legacy.bqui.json.
	sc.Styles = json.RawMessage(`{"v":1}`)
	if err = WriteSidecar(q, sc); err != nil {
		t.Fatal(err)
	}
	if pathExists(legPath) {
		t.Error("legacy .bqui.json still exists after WriteSidecar migration")
	}
	if !pathExists(SidecarPath(q)) {
		t.Errorf("migrated sidecar missing at %s", SidecarPath(q))
	}
}

func TestFileIdentitiesMoveAndLRUCap(t *testing.T) {
	db, _ := openTest(t)
	ctx := context.Background()
	tmp := t.TempDir()

	p1 := filepath.Join(tmp, "a", "sub", "one.sql")
	p2 := filepath.Join(tmp, "a", "sub", "two.sql")
	id1, err := db.FileIdentity(ctx, p1)
	if err != nil || id1 == "" {
		t.Fatalf("FileIdentity(p1) = %q, %v", id1, err)
	}
	id2, err := db.FileIdentity(ctx, p2)
	if err != nil || id2 == "" || id2 == id1 {
		t.Fatalf("FileIdentity(p2) = %q, %v", id2, err)
	}

	// Prefix directory move updates all nested file paths while preserving IDs.
	if err = db.MoveFileIdentity(ctx, filepath.Join(tmp, "a"), filepath.Join(tmp, "moved"), true); err != nil {
		t.Fatal(err)
	}

	np1 := filepath.Join(tmp, "moved", "sub", "one.sql")
	np2 := filepath.Join(tmp, "moved", "sub", "two.sql")
	got, err := db.LookupFileIdentities(ctx, []string{np1, np2, p1})
	if err != nil || got[np1] != id1 || got[np2] != id2 || got[p1] != "" {
		t.Fatalf("LookupFileIdentities after dir move = %+v, %v", got, err)
	}

	if path, perr := db.PathByFileIdentity(ctx, id1); perr != nil || path != CanonicalPath(np1) {
		t.Fatalf("PathByFileIdentity = %q, %v; want %q", path, perr, CanonicalPath(np1))
	}

	// LRU cap prunes oldest entries past maxFileIdentities.
	savedMax := maxFileIdentities
	maxFileIdentities = 3
	t.Cleanup(func() { maxFileIdentities = savedMax })

	var kept []string
	for i := range 5 {
		time.Sleep(2 * time.Millisecond)
		p := filepath.Join(tmp, "cap", string(rune('a'+i))+".sql")
		id, ferr := db.FileIdentity(ctx, p)
		if ferr != nil {
			t.Fatal(ferr)
		}
		kept = append(kept, id)
	}

	// Oldest entries were evicted; the 3 newest remain.
	if p, _ := db.PathByFileIdentity(ctx, kept[0]); p != "" {
		t.Errorf("oldest identity was not pruned: %q", p)
	}
	for _, id := range kept[2:] {
		if p, _ := db.PathByFileIdentity(ctx, id); p == "" {
			t.Errorf("recent identity %s was pruned", id)
		}
	}

	_ = slices.Clone(kept)
}

func TestSettingsRecentFoldersBoundAndDedupe(t *testing.T) {
	t.Parallel()

	var s Settings
	for i := range MaxRecentFolders + 3 {
		folder := filepath.Join("/repo", "f-"+string(rune('a'+i)))
		if !s.NoteRecentFolder(folder) {
			t.Fatalf("NoteRecentFolder(%s) = false", folder)
		}
	}

	if len(s.RecentFolders) != MaxRecentFolders {
		t.Fatalf("len(RecentFolders) = %d, want %d", len(s.RecentFolders), MaxRecentFolders)
	}

	newest := filepath.Join("/repo", "f-"+string(rune('a'+MaxRecentFolders+2)))
	if s.RecentFolders[0] != newest {
		t.Fatalf("newest recent = %q, want %q", s.RecentFolders[0], newest)
	}

	// Re-noting the front item is a no-op; re-noting an older item moves it to front.
	if s.NoteRecentFolder(s.RecentFolders[0]) {
		t.Fatal("re-noting front folder reported a change")
	}

	older := s.RecentFolders[4]
	if !s.NoteRecentFolder(older) || s.RecentFolders[0] != older || len(s.RecentFolders) != MaxRecentFolders {
		t.Fatalf("re-noting older folder failed: %v", s.RecentFolders)
	}

	if !s.ClearRecentFolders() || len(s.RecentFolders) != 0 || s.ClearRecentFolders() {
		t.Fatalf("ClearRecentFolders failed: %v", s.RecentFolders)
	}
}

func TestInspectForTrashAllowsOwnMetadataAndRejectsOthers(t *testing.T) {
	parent := t.TempDir()
	wbDir := filepath.Join(parent, "analytics")
	if err := os.MkdirAll(filepath.Join(wbDir, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}

	q1 := filepath.Join(wbDir, "revenue.sql")
	q2 := filepath.Join(wbDir, "sub", "margin.sql")
	for _, p := range []string{q1, q2} {
		if err := os.WriteFile(p, []byte("SELECT 1;\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate wbDir having been opened standalone previously, creating
	// <wbDir>/.bqlang/bqui/queries/{revenue.json,sub/margin.json} and tree.json.
	if err := WriteSidecar(q1, Sidecar{Chart: json.RawMessage(`{"v":1,"type":"bar"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := WriteSidecar(q2, Sidecar{Chart: json.RawMessage(`{"v":1,"type":"line"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := WriteTreeMeta(wbDir, TreeMeta{Titles: map[string]string{"revenue.sql": "Revenue"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wbDir, ".DS_Store"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	lib, err := OpenFolder(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()

	ls, hasOther, err := lib.InspectForTrash(wbDir)
	if err != nil || ls.Truncated || hasOther || len(ls.Queries) != 2 {
		t.Fatalf("own .bqlang/bqui metadata rejected: Truncated=%v hasOther=%v queries=%d err=%v",
			ls.Truncated, hasOther, len(ls.Queries), err)
	}
	if other, trunc, ferr := lib.FolderHasNonQueryFiles(wbDir); ferr != nil || other || trunc {
		t.Fatalf("FolderHasNonQueryFiles with own metadata = (%v, %v, %v), want (false, false, nil)", other, trunc, ferr)
	}

	// Non-bqui metadata, skipped trees, and symlinks must report hasOther=true, Truncated=false.
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{
			name: "bqlang-config",
			setup: func(t *testing.T, dir string) {
				p := filepath.Join(dir, ".bqlang", "config.toml")
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("[bigquery]\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "bqlang-snippets",
			setup: func(t *testing.T, dir string) {
				p := filepath.Join(dir, ".bqlang", "snippets", "s.toml")
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("sql = 'SELECT 1'\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "git-dir",
			setup: func(t *testing.T, dir string) {
				p := filepath.Join(dir, ".git", "config")
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("[core]\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "vendor-dir",
			setup: func(t *testing.T, dir string) {
				p := filepath.Join(dir, "vendor", "x.go")
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("package x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "symlink",
			setup: func(t *testing.T, dir string) {
				if err := os.Symlink(q1, filepath.Join(dir, "linked.sql")); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caseDir := filepath.Join(parent, "case-"+tc.name)
			if err := os.MkdirAll(caseDir, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(caseDir, "q.sql"), []byte("SELECT 1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, caseDir)

			cls, cOther, cerr := lib.InspectForTrash(caseDir)
			if cerr != nil || !cOther || cls.Truncated {
				t.Fatalf("InspectForTrash(%s) = (Truncated:%v, hasOther:%v, err:%v), want (false, true, nil)",
					tc.name, cls.Truncated, cOther, cerr)
			}
		})
	}

	// Depth truncation reports Truncated=true and hasOther=false.
	deepDir := filepath.Join(parent, "deep")
	deepFile := filepath.Join(deepDir, "d1/d2/d3/d4/d5/d6/d7/d8/d9/q.sql")
	if err := os.MkdirAll(filepath.Dir(deepFile), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deepFile, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dls, dOther, derr := lib.InspectForTrash(deepDir)
	if derr != nil || !dls.Truncated || dOther {
		t.Fatalf("deep InspectForTrash = (Truncated:%v, hasOther:%v, err:%v), want (true, false, nil)",
			dls.Truncated, dOther, derr)
	}
	if fOther, fTrunc, ferr := lib.FolderHasNonQueryFiles(deepDir); ferr != nil || fOther || !fTrunc {
		t.Fatalf("deep FolderHasNonQueryFiles = (%v, %v, %v), want (false, true, nil)", fOther, fTrunc, ferr)
	}
}
