//go:build darwin

package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func openUnmanagedShell(t *testing.T, root string) (*Shell, *store.Library) {
	t.Helper()

	lib, err := store.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ws, err := app.OpenWorkspace(app.WorkspaceOptions{
		DB:         db,
		QueriesDir: lib.Root,
		Library:    lib,
	})
	if err != nil {
		t.Fatal(err)
	}

	var s *Shell
	onMain(t, func() {
		var serr error
		s, serr = NewShell(Options{
			Deterministic: true,
			Backend:       &app.FakeBackend{},
			Queries:       &stubQueryBackend{},
			Jobs:          &app.FakeBackend{},
			SpillDir:      t.TempDir(),
			Workspace:     ws,
		})
		if serr != nil {
			t.Errorf("NewShell: %v", serr)
		}
	})
	if s == nil {
		t.Fatal("shell not created")
	}

	return s, lib
}

func TestWorkbooksCompactFoldersExpansionAndEmptySafety(t *testing.T) {
	// 1. Empty unmanaged folder creates zero files on disk.
	emptyRoot := t.TempDir()
	emptyShell, _ := openUnmanagedShell(t, emptyRoot)
	defer onMain(t, func() { objc.Msg(emptyShell.Window, "close") })

	entries, err := os.ReadDir(emptyRoot)
	if err != nil || len(entries) != 0 {
		t.Fatalf("opening empty folder created files: %v (%v)", entries, err)
	}

	// 2. Deep repository with compacted chains, empty/non-SQL folders, root SQL,
	// and collapsed-by-default behavior.
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	mustWrite := func(rel, content string) string {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	activePath := mustWrite("analytics/finance/q4/revenue.sql", "SELECT 1\n")
	mustWrite("marketing/campaigns/2026/ads.sql", "SELECT 2\n")
	mustWrite("docs/readme.md", "# not a query\n")
	mustWrite("dbt_packages/pkg/ignored.sql", "SELECT 3\n")
	mustWrite("root_scratch.sql", "SELECT 4\n")

	s, lib := openUnmanagedShell(t, repo)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	var asked string

	onMain(t, func() {
		s.OpenLibraryQuery(activePath)
		s.SelectSidebar(SidebarWorkbooks)

		p := s.Workbooks
		if got := p.FolderLabels(""); !slices.Equal(got, []string{"analytics/finance/q4", "marketing/campaigns/2026"}) {
			t.Errorf("root compacted folder labels = %q", got)

			return
		}

		if got := p.Queries(""); !slices.Equal(got, []string{"root_scratch"}) {
			t.Errorf("root queries = %q, want [root_scratch]", got)

			return
		}

		// Active query's folder starts expanded; unrelated folder starts collapsed.
		activeDirID, ok1 := p.ID(filepath.Dir(activePath))
		otherDirID, ok2 := p.ID(filepath.Join(lib.Root, "marketing", "campaigns", "2026"))
		if !ok1 || !ok2 {
			t.Errorf("folder IDs missing: %v %v", ok1, ok2)

			return
		}

		if !p.Outline.IsExpanded(activeDirID) {
			t.Error("open query's compacted folder did not start expanded")
		}

		if p.Outline.IsExpanded(otherDirID) {
			t.Error("unrelated compacted folder started expanded instead of collapsed")
		}

		// Custom query title with / and : sanitizes filename while showing custom title.
		q, ok := s.Workspace.CurrentQuery()
		if !ok {
			t.Error("no current query")

			return
		}

		s.MoveQuery(q, q.Workbook, "Q4: Revenue / Margin (USD)")
		if got := p.Queries("analytics/finance/q4"); !slices.Equal(got, []string{"Q4: Revenue / Margin (USD)"}) {
			t.Errorf("queries after custom title rename = %q", got)

			return
		}

		cq, _ := s.Workspace.CurrentQuery()
		if strings.ContainsAny(filepath.Base(cq.Path), "/:") {
			t.Errorf("sanitized filename still holds invalid chars: %s", cq.Path)
		}

		if tip := s.queryTip(cq); !strings.Contains(tip, filepath.Base(cq.Path)) {
			t.Errorf("tooltip %q does not show underlying filename %s", tip, filepath.Base(cq.Path))
		}

		// Filter matches both custom title and sanitized filename stem.
		p.SetFilter("margin (usd)")
		if got := p.Queries("analytics/finance/q4"); len(got) != 1 {
			t.Errorf("filter by custom title = %q", got)
		}

		p.SetFilter(cq.Name)
		if got := p.Queries("analytics/finance/q4"); len(got) != 1 {
			t.Errorf("filter by filename stem = %q", got)
		}
		p.SetFilter("")

		// Return key triggers rename prompt pre-filled with the custom display title.
		s.SetPrompt(func(message, _, value string) (string, bool) {
			asked = message + "|" + value

			return "", false
		})
		qid, _ := p.ID(cq.Path)
		if !p.onKey(qid, appkit.Key{Code: appkit.KeyReturn}) {
			t.Error("Return key not handled on query row")
		}
	})

	onMain(t, func() {
		s.SetPrompt(nil)
		if asked != "Rename Query|Q4: Revenue / Margin (USD)" {
			t.Errorf("Return key prompt = %q, want Rename Query|Q4: Revenue / Margin (USD)", asked)
		}
	})

	// 3. TrashWorkbook refuses folders that hold non-SQL files.
	mixedPath := mustWrite("mixed/q.sql", "SELECT 1\n")
	keepNote := mustWrite("mixed/notes.py", "print('keep')\n")
	onMain(t, func() {
		s.Results.ClearProblem()
		s.Workbooks.rebuild()
		s.TrashWorkbook(store.Workbook{Name: "mixed", Path: filepath.Dir(mixedPath)})
	})

	if !waitFor(5*time.Second, func() bool {
		var done bool
		onMain(t, func() { done = !s.trashInspecting })

		return done
	}) {
		t.Fatal("TrashWorkbook inspection did not finish")
	}

	var bannerShown bool
	var bannerDetail string
	onMain(t, func() {
		bannerShown = s.Results.Banner.Visible()
		_, bannerDetail, _ = s.Results.Banner.Text()
	})
	if !bannerShown || !strings.Contains(bannerDetail, "contains files other than queries") {
		t.Errorf("TrashWorkbook rejection banner = (%v, %q), want non-query warning", bannerShown, bannerDetail)
	}

	if _, err := os.Stat(keepNote); err != nil {
		t.Fatalf("TrashWorkbook deleted folder containing non-SQL file: %v", err)
	}
}

func TestWorkbooksDragReorderAndMove(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(rel, sql string) string {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(sql), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	qA := write("alpha/a1.sql", "SELECT 'a1'\n")
	qA2 := write("alpha/a2.sql", "SELECT 'a2'\n")
	qA3 := write("alpha/a3.sql", "SELECT 'a3'\n")
	qB := write("beta/b1.sql", "SELECT 'b1'\n")

	s, lib := openUnmanagedShell(t, repo)
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	onMain(t, func() {
		s.OpenLibraryQuery(qA)
		s.SelectSidebar(SidebarWorkbooks)

		// Give a1 a custom title and sidecar before moving it across folders.
		cur, _ := s.Workspace.CurrentQuery()
		s.MoveQuery(cur, "alpha", "Alpha: First / Query")
		cur, _ = s.Workspace.CurrentQuery()
		qA = cur.Path
		if err := store.WriteSidecar(qA, store.Sidecar{Chart: []byte(`{"v":1}`)}); err != nil {
			t.Errorf("WriteSidecar: %v", err)

			return
		}

		p := s.Workbooks
		idA1, _ := p.ID(qA)
		idA2, _ := p.ID(qA2)
		idA3, _ := p.ID(qA3)
		idAlpha, _ := p.ID(filepath.Join(lib.Root, "alpha"))
		_ = qB

		// Reject dropping onto table groups and onto own current parent (-1).
		if ok, _, _ := p.ValidateDrop(idA1, tablesDstID, -1); ok {
			t.Error("accepted drop onto Destination Tables group")
		}

		if ok, _, _ := p.ValidateDrop(idA1, idAlpha, -1); ok {
			t.Error("accepted no-op drop onto own parent folder")
		}

		if ok, _, _ := p.ValidateDrop(idAlpha, idAlpha, -1); ok {
			t.Error("accepted folder drop onto itself")
		}

		// Clamp root drop above table groups.
		if ok, parent, idx := p.ValidateDrop(idA3, 0, 99); !ok || parent != 0 || idx != 2 {
			t.Errorf("root clamp = (%v, %d, %d), want (true, 0, 2)", ok, parent, idx)
		}

		// Leaf query retargeting: natural order in alpha is [a2, a3, Alpha...],
		// so dropping a3 upward onto a2 retargets to slot 0, and downward onto
		// Alpha... retargets to slot 3.
		if ok, parent, idx := p.ValidateDrop(idA3, idA2, -1); !ok || parent != idAlpha || idx != 0 {
			t.Errorf("upward leaf retarget = (%v, %d, %d), want (true, %d, 0)", ok, parent, idx, idAlpha)
		}

		if ok, parent, idx := p.ValidateDrop(idA3, idA1, -1); !ok || parent != idAlpha || idx != 3 {
			t.Errorf("downward leaf retarget = (%v, %d, %d), want (true, %d, 3)", ok, parent, idx, idAlpha)
		}

		// Same-parent sibling reorder: move a3 to slot 0 of alpha, and verify ⌘1
		// (querySlot(1)) matches the new order.
		if !p.AcceptDrop(idA3, idAlpha, 0) {
			t.Error("same-parent reorder failed")

			return
		}

		if got := p.Queries("alpha"); !slices.Equal(got, []string{"a3", "a2", "Alpha: First / Query"}) {
			t.Errorf("alpha order after reorder = %q", got)
		}

		if slot1, ok := s.querySlot(1); !ok || slot1.Name != "a3" {
			t.Errorf("⌘1 slot after reorder = %+v (%v), want a3", slot1, ok)
		}

		// While filter is active, sibling reorder is rejected, cross-folder move is allowed.
		p.SetFilter("a")
		if ok, _, _ := p.ValidateDrop(idA2, idAlpha, 0); ok {
			t.Error("accepted sibling reorder while filter is active")
		}
		p.SetFilter("")

		// Cross-parent move: move custom-titled open query a1 into beta at slot 0.
		idA1, _ = p.ID(qA)
		idBeta, _ := p.ID(filepath.Join(lib.Root, "beta"))
		if !p.AcceptDrop(idA1, idBeta, 0) {
			t.Error("cross-parent query move failed")

			return
		}

		if got := p.Queries("beta"); !slices.Equal(got, []string{"Alpha: First / Query", "b1"}) {
			t.Errorf("beta after move = %q", got)
		}

		movedCur, ok := s.Workspace.CurrentQuery()
		if !ok || movedCur.Workbook != "beta" || movedCur.DisplayTitle() != "Alpha: First / Query" {
			t.Errorf("open query did not relink to beta with custom title: %+v (%v)", movedCur, ok)

			return
		}

		if sc, exists, err := store.ReadSidecar(movedCur.Path); err != nil || !exists || string(sc.Chart) != `{"v":1}` {
			t.Errorf("sidecar did not follow cross-folder drag move: %+v exists=%v err=%v", sc, exists, err)
		}

		// Cross-parent folder move: drag folder beta into alpha!
		idAlpha, _ = p.ID(filepath.Join(lib.Root, "alpha"))
		idBeta, _ = p.ID(filepath.Join(lib.Root, "beta"))
		if !p.AcceptDrop(idBeta, idAlpha, -1) {
			t.Error("cross-parent folder move failed")

			return
		}

		movedCur, ok = s.Workspace.CurrentQuery()
		if !ok || movedCur.Workbook != "alpha/beta" {
			t.Errorf("open query inside moved folder did not relink to alpha/beta: %+v (%v)", movedCur, ok)
		}

		// Ancestor into descendant is rejected.
		idAlpha, _ = p.ID(filepath.Join(lib.Root, "alpha"))
		idAlphaBeta, _ := p.ID(filepath.Join(lib.Root, "alpha", "beta"))
		if ok, _, _ := p.ValidateDrop(idAlpha, idAlphaBeta, -1); ok {
			t.Error("accepted ancestor folder drop into its own descendant")
		}

		if muts := appkit.ReentrantMutations(); len(muts) != 0 {
			t.Errorf("unexpected reentrant outline mutations: %v", muts)
		}
	})
}

func TestOpenFolderFocusReuseProxyIconAndMultiRootSubtitles(t *testing.T) {
	// Start from an empty unmanaged folder so window 1 has an untouched unlinked buffer.
	emptyDir := t.TempDir()
	s1, _ := openUnmanagedShell(t, emptyDir)
	appInst := s1.App

	defer onMain(t, func() {
		for _, w := range appInst.Windows() {
			w.closing = true
			objc.Msg(w.Window, "close")
		}
	})

	repoA := t.TempDir()
	repoB := t.TempDir()
	qAPath := filepath.Join(repoA, "finance", "rev.sql")
	qBPath := filepath.Join(repoB, "ops", "cost.sql")
	for _, p := range []string{qAPath, qBPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("SELECT 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	canonEmpty, _ := store.CanonicalDir(emptyDir)
	canonA, _ := store.CanonicalDir(repoA)
	canonB, _ := store.CanonicalDir(repoB)

	onMain(t, func() {
		// Unlinked buffer in an open folder points representedURL at the folder root.
		if got := appkit.WindowRepresentedPath(s1.Window); store.CanonicalPath(got) != canonEmpty {
			t.Errorf("unlinked folder representedURL = %q, want %q", got, canonEmpty)

			return
		}

		// 1. Opening repoA reuses the untouched unlinked window in place.
		reused := appInst.OpenFolder(repoA)
		if reused != s1 || len(appInst.Windows()) != 1 {
			t.Errorf("OpenFolder did not reuse untouched empty window: got %v, windows=%d", reused, len(appInst.Windows()))

			return
		}

		if appInst.LibraryRefCount(canonEmpty) != 0 || appInst.LibraryRefCount(canonA) != 1 {
			t.Errorf("refcounts after reuse: empty=%d repoA=%d", appInst.LibraryRefCount(canonEmpty), appInst.LibraryRefCount(canonA))

			return
		}

		// Linked query sets representedURL to the .sql file path.
		if got := appkit.WindowRepresentedPath(s1.Window); store.CanonicalPath(got) != store.CanonicalPath(qAPath) {
			t.Errorf("linked query representedURL = %q, want %q", got, qAPath)
		}

		// Single root open: subtitle does not carry root prefix.
		if sub := objc.GoString(objc.Msg(s1.Window, "subtitle")); sub != "finance" {
			t.Errorf("single-root subtitle = %q, want finance", sub)
		}

		// 2. Opening repoB while s1 has a linked query opens a second window.
		s2 := appInst.OpenFolder(repoB)
		if s2 == nil || s2 == s1 || len(appInst.Windows()) != 2 {
			t.Errorf("OpenFolder(repoB) = %v, windows=%d; want new window", s2, len(appInst.Windows()))

			return
		}

		// With 2 distinct folder roots open, both windows prefix their subtitle with root base name.
		sub1 := objc.GoString(objc.Msg(s1.Window, "subtitle"))
		sub2 := objc.GoString(objc.Msg(s2.Window, "subtitle"))
		want1 := filepath.Base(canonA) + " · finance"
		want2 := filepath.Base(canonB) + " · ops"
		if sub1 != want1 || sub2 != want2 {
			t.Errorf("multi-root subtitles = (%q, %q), want (%q, %q)", sub1, sub2, want1, want2)
		}

		// 3. Re-opening repoA focuses s1 instead of opening a duplicate window.
		focused := appInst.OpenFolder(repoA)
		if focused != s1 || len(appInst.Windows()) != 2 {
			t.Errorf("OpenFolder(repoA again) = %v, windows=%d; want existing s1 focused", focused, len(appInst.Windows()))
		}
	})
}

func TestRestorePreservesTableGroupFoldsAndExpandedFolders(t *testing.T) {
	repo := t.TempDir()
	activeDir := filepath.Join(repo, "active", "sub")
	otherDir := filepath.Join(repo, "other")
	if err := os.MkdirAll(activeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}

	activePath := filepath.Join(activeDir, "q1.sql")
	if err := os.WriteFile(activePath, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "q2.sql"), []byte("SELECT 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(t.TempDir(), "bqui.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	lib, err := store.OpenFolder(repo)
	if err != nil {
		t.Fatal(err)
	}

	ws, err := app.OpenWorkspace(app.WorkspaceOptions{
		DB:         db,
		QueriesDir: lib.Root,
		Library:    lib,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ws.Open(activePath); err != nil {
		t.Fatal(err)
	}

	enc, err := store.EncodeLayout(store.Layout{Windows: []store.WindowLayout{
		{
			ID:  store.FirstWindow,
			Tab: store.FirstWindow,
			UI: store.UIState{
				Sidebar:              "workbooks",
				ExpandedFolders:      []string{"other"},
				CollapsedTableGroups: []string{"reference"},
			},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SaveLayout(context.Background(), enc); err != nil {
		t.Fatal(err)
	}

	st, err := app.OpenState(app.StateOptions{DB: db})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}
	var s *Shell
	onMain(t, func() {
		var serr error
		s, serr = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       &stubQueryBackend{},
			Jobs:          fake,
			SpillDir:      t.TempDir(),
			Workspace:     ws,
			State:         st,
		})
		if serr != nil {
			t.Errorf("NewShell: %v", serr)

			return
		}

		if s.Workbooks.TableGroupExpanded("reference") {
			t.Error("reference table group unexpectedly expanded on first restore")
		}
	})
	if s == nil {
		t.Fatal("shell not created")
	}
	defer onMain(t, s.Close)

	// Flush state while the window is open (as on app quit), then reopen in
	// RestoreSafe (no Started() call) to mirror the check -> safe sequence.
	st.Close()

	st2, err := app.OpenState(app.StateOptions{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	if st2.Mode() != app.RestoreSafe {
		t.Errorf("second launch mode = %v, want RestoreSafe", st2.Mode())
	}

	saved := st2.Window(store.FirstWindow).Launch()
	if !slices.Equal(saved.CollapsedTableGroups, []string{"reference"}) {
		t.Errorf("saved CollapsedTableGroups after launch = %q, want [reference]", saved.CollapsedTableGroups)
	}
	if !slices.Contains(saved.ExpandedFolders, "other") {
		t.Errorf("saved ExpandedFolders after launch = %q, missing \"other\"", saved.ExpandedFolders)
	}
	if !slices.Contains(saved.ExpandedFolders, "active/sub") {
		t.Errorf("saved ExpandedFolders after launch = %q, missing active query folder \"active/sub\"", saved.ExpandedFolders)
	}
}
