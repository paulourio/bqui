//go:build darwin

package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/export"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/store"
)

// P1-08 (S7-1): Concurrent close of the last two editor windows must still
// route the survivor through lastWindowClose so dirty Settings TOML prompts
// and Cancel keeps the last window open.
func TestAuditS7_1_ConcurrentTwoWindowCloseWipesLastWindowState(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")

	var w2 *Shell
	onMain(t, func() { w2 = w1.NewWindow() })
	if w2 == nil {
		t.Fatal("failed to open second window")
	}

	var asked int
	onMain(t, func() {
		w1.ShowPreferences()
		p := w1.prefs
		if err := p.ensureWeb(); err != nil {
			t.Fatal(err)
		}
		p.confirm = func(string, string, ...string) int {
			asked++
			return alertSecond + 1 // Cancel
		}
		p.dirty = true

		// User presses ⌘W on both windows while afterEditorReports is in flight.
		_ = w1.shouldClose()
		_ = w2.shouldClose()
	})

	waitMain(t, "first window closed and survivor prompted", func() bool { return w1.Closed() && asked == 1 })

	onMain(t, func() {
		if asked != 1 {
			t.Fatalf("expected dirty Settings prompt once, got %d", asked)
		}
		if len(w1.Windows()) != 1 {
			t.Fatalf("expected 1 surviving editor window, got %d", len(w1.Windows()))
		}
		if w2.Closed() {
			t.Fatal("expected surviving last window w2 to stay open after Cancel")
		}
		if !objc.Send[bool](w1.prefs.window, "isVisible") {
			t.Fatal("expected Settings window to remain visible after Cancel")
		}
		w1.prefs.dirty = false
		objc.Msg(w1.prefs.window, "close")
		w2.Close()
	})
}

// P1-09 (S7-2): A stale async RunRequest (whose statement resolution completed
// after switching to an Open Job draft or another query) must be dropped
// without materializing the draft or executing against the new document.
func TestAuditS7_2_StaleRunFromEditorExecutesAgainstSwitchedDraft(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 'from_query_a'", "SELECT 'from_query_b'")
	defer onMain(t, s.Close)

	var draftPath string
	onMain(t, func() {
		docA := s.Workspace.DocKey()

		// User switches to an Open Job draft while Run Statement at Cursor for docA was resolving.
		if err := s.Workspace.OpenDraft(
			bq.JobRef{Project: "p", Location: "US", JobID: "job_123"},
			"SELECT 'untouched_draft'",
			"wb",
			time.Now(),
		); err != nil {
			t.Fatal(err)
		}
		d, ok := s.Workspace.Draft()
		if !ok {
			t.Fatal("expected active draft")
		}
		draftPath = d.Path
		s.showDocument()

		// Late callback from Editor.OnRun arrives carrying req.Doc == docA != Workspace.DocKey().
		s.runFromEditor(RunRequest{
			Doc:    docA,
			SQL:    "SELECT 'from_query_a'",
			Text:   "SELECT 'from_query_a'",
			Origin: app.RunOrigin{},
			Placed: true,
		})

		if s.Results.Current() != nil || s.editorRun != nil {
			t.Fatalf("expected stale runFromEditor to be dropped, got current=%v editorRun=%v",
				s.Results.Current(), s.editorRun)
		}
	})

	if _, err := os.Stat(draftPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected untouched draft %s not to be materialized on disk, stat err=%v", draftPath, err)
	}
}

// P1-11 (S7-3): Selecting another workbook in Settings must not mutate
// p.wbIndex before resolveDirty completes; clicking Cancel must keep p.wbIndex
// and p.workbook synchronized with p.view.
func TestAuditS7_3_SettingsWorkbookCancelCorruptsWbIndex(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	fillWorkbook(t, lib, "wb_other", 1)

	onMain(t, func() {
		s.ShowPreferences()
		p := s.prefs
		if err := p.ensureWeb(); err != nil {
			t.Fatal(err)
		}
		p.selectTab(int(settings.LevelWorkbook))
		origIdx := p.wbIndex
		origDir := p.view.Tab.Dir

		otherIdx := -1
		for i, dir := range p.workbooks {
			if strings.HasSuffix(dir, "wb_other") {
				otherIdx = i
				break
			}
		}
		if otherIdx < 0 || otherIdx == origIdx {
			t.Fatalf("missing second workbook in %v", p.workbooks)
		}

		p.dirty = true
		p.confirm = func(string, string, ...string) int { return alertSecond + 1 } // Cancel

		appkit.ChoosePopUpItem(p.workbook, otherIdx)

		_, envTab := p.env(p.view.Tab.Level)
		if p.wbIndex != origIdx || appkit.PopUpIndex(p.workbook) != origIdx {
			t.Fatalf("expected wbIndex=%d and popup=%d after Cancel, got wbIndex=%d popup=%d",
				origIdx, origIdx, p.wbIndex, appkit.PopUpIndex(p.workbook))
		}
		if p.view.Tab.Dir != origDir || envTab.Dir != origDir {
			t.Fatalf("expected p.view.Tab.Dir=%q == envTab.Dir=%q == %q after Cancel",
				p.view.Tab.Dir, envTab.Dir, origDir)
		}

		p.dirty = false
		objc.Msg(p.window, "close")
	})
}

// P2-53 (S7-4): canReuseForFolder must return false while a parked query is
// running, and switchLibraryInPlace must drop any parked runs rather than
// stranding them from the previous library.
func TestAuditS7_4_SwitchLibraryInPlaceStrandsParkedRuns(t *testing.T) {
	fake := &app.FakeBackend{Latency: 5 * time.Second}
	tmp := t.TempDir()
	lib1, err := store.OpenLibrary(filepath.Join(tmp, "lib1"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}
	wb1, err := lib1.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	q1, err := lib1.CreateQuery(wb1.Name, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	lib2, err := store.OpenLibrary(filepath.Join(tmp, "lib2"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib1, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	var s *Shell
	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: ws,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
		s.OpenLibraryQuery(q1.Path)
		s.RunSQL("SELECT 1")
		// Park q1's active run onto an empty clean scratch tab.
		s.Workspace.New()
		s.showDocument()
		if s.canReuseForFolder() {
			t.Fatal("expected canReuseForFolder() == false with parked running query")
		}
		if err := s.switchLibraryInPlace(lib2); err != nil {
			t.Fatal(err)
		}
		if len(s.ParkedRuns()) != 0 {
			t.Fatalf("expected 0 parked runs after switchLibraryInPlace, got %d", len(s.ParkedRuns()))
		}
		if s.workspace().Library() != lib2 {
			t.Fatal("expected s.workspace() to reflect lib2 after switchLibraryInPlace")
		}
		s.Close()
	})
}

// P2-54 (S7-5): Shell.busy() must return true while a running query is parked
// on another document.
func TestAuditS7_5_BusyIgnoresParkedRunningQuery(t *testing.T) {
	fake := &app.FakeBackend{Latency: 5 * time.Second}
	tmp := t.TempDir()
	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}
	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	q1, err := lib.CreateQuery(wb.Name, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	q2, err := lib.CreateQuery(wb.Name, "SELECT 2")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	var s *Shell
	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: ws,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
		s.OpenLibraryQuery(q1.Path)
		s.RunSQL("SELECT 1")
		if !s.busy() {
			t.Fatal("expected busy() == true before switching queries")
		}
		// Switch to q2, parking q1's active run.
		s.OpenLibraryQuery(q2.Path)
		if s.runningQueries() != 1 || !s.busy() {
			t.Fatalf("expected runningQueries()=1 and busy()=true with parked running query, got running=%d busy=%v",
				s.runningQueries(), s.busy())
		}
		s.Close()
	})
}

// P2-55 (S7-6): SelectedWorkbook() must honor UnifiedSidebar.Outline selection
// and resetInterface(true) must clear user-expanded folders in s.unified.open.
func TestAuditS7_6_HiddenOutlineIgnoredInUnifiedSidebarCommands(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	fillWorkbook(t, lib, "reports", 1)

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.Workbooks.rebuild()
		s.unified.Refresh()

		folderID, ok := rowByKey(s.unified, "dir:reports")
		if !ok {
			t.Fatal("missing dir:reports in unified sidebar")
		}
		s.unified.Outline.Select(folderID)
		s.unified.onExpand(folderID)

		if got := s.Workbooks.SelectedWorkbook(); got != "reports" {
			t.Fatalf("expected SelectedWorkbook() == %q from unified selection, got %q", "reports", got)
		}

		s.resetInterface(true)
		if s.unified.open[folderID] || s.unified.Outline.IsExpanded(folderID) {
			t.Fatal("expected dir:reports collapsed and cleared from s.unified.open after resetInterface(true)")
		}
		if s.unified.open[s.unified.idOf(sectionPrefix+"queries")] {
			t.Fatal("expected section:queries cleared from s.unified.open after resetInterface(true)")
		}
	})
}

// P2-56 (S7-7): Switching documents and receiving a late onCost for Query A
// must not display Query A's SQLErrors banner on Query B.
func TestAuditS7_7_StaleOnCostAndShowDocumentLeakAcrossQueries(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT bad", "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		uriA := "file://" + filepath.ToSlash(qs[0].Path)
		s.onCost(app.DocCost{
			URI:        uriA,
			ErrorCount: 1,
			Errors:     []app.CostError{{Line: 1, Column: 8, Message: "Unrecognized name: bad"}},
		})
		if objc.Send[bool](s.sqlErrorBar, "isHidden") {
			t.Fatal("expected Query A cost errors to show sqlErrorBar on Query A")
		}

		// Switch to clean Query B: Query A's banner must disappear.
		s.OpenLibraryQuery(qs[1].Path)
		if !objc.Send[bool](s.sqlErrorBar, "isHidden") {
			t.Fatal("expected sqlErrorBar hidden after switching to Query B")
		}

		// Late dry-run cost arrives for Query A after Query B is already open.
		s.onCost(app.DocCost{
			URI:        uriA,
			ErrorCount: 1,
			Errors:     []app.CostError{{Line: 1, Column: 8, Message: "Unrecognized name: bad"}},
		})

		if !objc.Send[bool](s.sqlErrorBar, "isHidden") {
			t.Fatal("expected stale Query A cost to be ignored on Query B")
		}
		if total := s.Diags.data.Total; total != 0 {
			t.Fatalf("expected Diags to filter stale URI (Total=0), got %d", total)
		}
	})
}

// P2-58 (S7-9): App.NewWindow() must load Workbooks even when starting on
// SidebarExplorer so UnifiedSidebar's Folders section is populated and
// expandable, and existing windows see the new window's query.
func TestAuditS7_9_NewWindowStartsWithEmptyUnexpandableFolders(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	var w2 *Shell
	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Fatal("NewWindow returned nil")
		}
		defer w2.Close()

		secID, ok := rowByKey(w2.unified, "section:queries")
		if !ok {
			t.Fatal("missing section:queries header")
		}
		if kids := w2.unified.nodes[secID].kids; len(kids) == 0 {
			t.Fatal("expected NewWindow Folders section to be populated, got 0 kids")
		}
		if !w2.Workbooks.read {
			t.Fatal("expected NewWindow Workbooks to be read")
		}
	})
}

// P2-59 (S7-10): rebindResultsRun must only rebind when s.resultsFile.run
// matches prevID, so a derived column on a History/OpenJob run never steals an
// earlier saved query's FileID.
func TestAuditS7_10_RebindResultsRunStealsPreviousQueryFileID(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		origFileID := s.Workspace.FileID()
		if origFileID == "" {
			t.Fatal("expected non-empty FileID")
		}
		s.RunSQL("SELECT 1")
		firstRun := s.Results.Current()
		if firstRun == nil || s.resultsFileOf(firstRun.Snapshot().ID) != origFileID {
			t.Fatal("expected first run bound to origFileID")
		}

		// Open an unrelated History job (showRunCore clears s.resultsFile).
		histRun := s.Runner.OpenJob(bq.JobRef{Project: "p", Location: "US", JobID: "j1"})
		s.showRun(histRun)
		if got := s.resultsFileOf(histRun.Snapshot().ID); got != "" {
			t.Fatalf("histRun should have no fileID initially, got %q", got)
		}

		// Promoting a derived column on histRun must not steal origFileID.
		derivedRun := s.Runner.OpenJob(bq.JobRef{Project: "p", Location: "US", JobID: "j2"})
		s.promoteDerivedRun(histRun.Snapshot().ID, derivedRun)
		if got := s.resultsFileOf(derivedRun.Snapshot().ID); got != "" {
			t.Fatalf("derived history run stole fileID %q, got %q", origFileID, got)
		}
		derivedRun.Release()
	})
}

// P2-50 (S7-12): Repeated openPicker / closePicker must not leak retained
// NSColors into Shell.themeColors.
func TestAuditS7_12_OpenPickerLeaksThemeColorsOnEveryOpen(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		before := len(s.themeColors)
		for range 3 {
			s.openPicker()
			s.closePicker()
		}
		after := len(s.themeColors)
		if after != before {
			t.Fatalf("expected s.themeColors unchanged across openPicker/closePicker cycles, got %d -> %d", before, after)
		}
	})
}

// recordingQueryBackend wraps FakeBackend to record the last QueryRequest.
type recordingQueryBackend struct {
	*app.FakeBackend
	mu  sync.Mutex
	req bq.QueryRequest
}

func (r *recordingQueryBackend) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	r.mu.Lock()
	r.req = req
	r.mu.Unlock()

	return r.FakeBackend.Query(ctx, req)
}

func (r *recordingQueryBackend) lastReq() bq.QueryRequest {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.req
}

// P1-10: RunFileSQL for an unopened file resolves that file's FileID instead of
// s.Workspace.FileID() and skips s.Workspace.Prepare(&req).
func TestP1_10_RunFileSQLUsesTargetFileIDAndSkipsOpenSession(t *testing.T) {
	rec := &recordingQueryBackend{FakeBackend: &app.FakeBackend{}}
	s, _, qs := newLibraryShellWith(t, func(o *Options) {
		o.Backend = rec
		o.Queries = rec
		o.Jobs = rec
	}, "SELECT 1", "SELECT 2")
	defer onMain(t, s.Close)

	id2, err := store.QueryID(qs[1].Path)
	if err != nil || id2 == "" {
		t.Fatalf("QueryID(%s) = (%q, %v)", qs[1].Path, id2, err)
	}

	var run *app.Run
	onMain(t, func() {
		if id1 := s.Workspace.FileID(); id1 == "" || id1 == id2 {
			t.Fatalf("expected distinct open fileID (%q) and target fileID (%q)", id1, id2)
		}

		s.Workspace.SetSessionMode(true)
		s.RunFileSQL("SELECT 2", qs[1].Path)
		run = s.Results.Current()
		if run == nil {
			t.Fatal("RunFileSQL started no run")
		}

		runID := run.Snapshot().ID
		if got := s.resultsFileOf(runID); got != id2 {
			t.Fatalf("resultsFileOf(%d) = %q, want %q", runID, got, id2)
		}
		if got := s.runFiles[runID]; got != id2 {
			t.Fatalf("runFiles[%d] = %q, want %q", runID, got, id2)
		}
	})

	waitDone(t, run)

	gotReq := rec.lastReq()
	if gotReq.CreateSession || gotReq.SessionID != "" {
		t.Fatalf("expected RunFileSQL on unopened file to skip Workspace.Prepare, got CreateSession=%v SessionID=%q",
			gotReq.CreateSession, gotReq.SessionID)
	}
}

// P2-50: Shell.Close unbinds UnifiedSidebar search navigation and
// InspectorPane.Close resets preview and releases scale shade NSColors.
func TestP2_50_ShellCloseUnbindsUnifiedAndInspectorReleasesShades(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	unbound := false
	onMain(t, func() {
		orig := s.unified.unbind
		s.unified.unbind = func() {
			unbound = true
			if orig != nil {
				orig()
			}
		}

		s.Inspector.preview.scales.shades[0] = objc.Retain(appkit.RGB(1, 0, 0, 1))
		s.Inspector.parts.pane.scales.shades[0] = objc.Retain(appkit.RGB(0, 1, 0, 1))

		s.Close()

		if !unbound {
			t.Fatal("expected Shell.Close() to call s.unified.Close()")
		}
		if s.Inspector.preview.scales.shades[0] != objc.Nil {
			t.Fatal("expected InspectorPane.Close() to release preview shades")
		}
		if s.Inspector.parts.pane.scales.shades[0] != objc.Nil {
			t.Fatal("expected InspectorPane.Close() to release partitions shades")
		}
	})
}

// P2-57: UnifiedSidebar renders app.QueryNote items as secondary non-actionable rows.
func TestP2_57_UnifiedSidebarRendersQueryNoteNonActionable(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		s.Workbooks.tree.RootTruncated = true
		s.Workbooks.tree.FolderLimit = 500
		s.unified.Refresh()

		noteKey := "note:" + s.Workbooks.tree.Root + "\x00note"
		noteID, ok := rowByKey(s.unified, noteKey)
		if !ok {
			t.Fatalf("missing QueryNote row %q in unified sidebar", noteKey)
		}

		cell := (unifiedSource{s.unified}).Cell(noteID)
		if !cell.Secondary || cell.Title == "" || cell.ToolTip == "" || cell.Symbol != "" {
			t.Fatalf("unexpected QueryNote cell: %+v", cell)
		}

		n := s.unified.nodes[noteID]
		if wid, ok := s.unified.queriesID(n); ok || wid != 0 {
			t.Fatalf("expected queriesID false for note node, got (%d, %v)", wid, ok)
		}
		if m := s.unified.menu(noteID); m != nil {
			t.Fatalf("expected nil context menu for note node, got %d items", len(m))
		}
	})
}

// P2-60: RefreshInformationSchema must refresh sibling windows' catalogs only
// after RefreshInformationSchema completes and must clear InspectorPane caches.
func TestP2_60_RefreshInformationSchemaRefreshesSiblingAfterAndClearsCache(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	var w2 *Shell
	gate := make(chan struct{})
	started := make(chan struct{}, 1)

	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Fatal("NewWindow returned nil")
		}

		w1.opts.Live = true
		w1.Inspector.store("p.d.t", &bigquery.Table{})
		w2.Inspector.store("p.d.t", &bigquery.Table{})

		w1.refreshInfoSchema = func(context.Context, []string) (catalog.InfoSchemaRefresh, error) {
			started <- struct{}{}
			<-gate

			return catalog.InfoSchemaRefresh{}, nil
		}

		w1.RefreshInformationSchema()
	})
	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshInformationSchema goroutine did not start")
	}

	// While RefreshInformationSchema is still in flight, sibling refresh must not have run.
	time.Sleep(50 * time.Millisecond)
	onMain(t, func() {
		if w2.refresh.done != 0 {
			t.Fatalf("expected sibling w2 refresh deferred until completion, got done=%d", w2.refresh.done)
		}
		if _, ok := w1.Inspector.cached("p.d.t"); !ok {
			t.Fatal("expected w1 cache still present before completion")
		}
	})

	close(gate)
	waitMain(t, "both windows refreshed after InfoSchema completion", func() bool {
		return w1.refresh.done > 0 && w2.refresh.done > 0
	})

	onMain(t, func() {
		if _, ok := w1.Inspector.cached("p.d.t"); ok {
			t.Fatal("expected w1.Inspector cache cleared after RefreshInformationSchema")
		}
		if _, ok := w2.Inspector.cached("p.d.t"); ok {
			t.Fatal("expected w2.Inspector cache cleared after RefreshInformationSchema")
		}
	})
}

// P3-22: UnifiedSidebar renders star.fill on starred datasets and AddProject /
// ToggleStar broadcast updates to sibling open windows.
func TestP3_22_UnifiedStarredSymbolAndSiblingBroadcast(t *testing.T) {
	w1, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, w1.Close)

	var w2 *Shell
	onMain(t, func() {
		w2 = w1.NewWindow()
		if w2 == nil {
			t.Fatal("NewWindow returned nil")
		}

		w1.AddProject("proj-sibling-sync")
		if _, ok := w2.Explorer.Model.Find("proj-sibling-sync", "", ""); !ok {
			t.Fatal("expected AddProject to pin proj-sibling-sync in sibling window w2")
		}

		w1.RevealObject(app.FakeProject + ".analytics.users")
		w2.RevealObject(app.FakeProject + ".analytics.users")
	})
	defer onMain(t, func() {
		if w2 != nil {
			w2.Close()
		}
	})

	waitMain(t, "analytics dataset loaded in both windows", func() bool {
		_, ok1 := w1.Explorer.Model.Find(app.FakeProject, "analytics", "")
		_, ok2 := w2.Explorer.Model.Find(app.FakeProject, "analytics", "")

		return ok1 && ok2
	})

	onMain(t, func() {
		ds := app.ObjectInfo{Kind: app.KindDataset, Project: app.FakeProject, Dataset: "analytics"}
		w1.Explorer.ToggleStar(ds)

		w1.unified.Refresh()
		w2.unified.Refresh()

		ds1, _ := w1.Explorer.Model.Find(app.FakeProject, "analytics", "")
		ds2, _ := w2.Explorer.Model.Find(app.FakeProject, "analytics", "")
		if !w2.Explorer.Model.IsStarred(ds2) {
			t.Fatal("expected ToggleStar to propagate starred dataset to sibling window w2")
		}

		r1, ok1 := rowByKey(w1.unified, "node:"+strconv.FormatUint(ds1, 10))
		r2, ok2 := rowByKey(w2.unified, "node:"+strconv.FormatUint(ds2, 10))
		if !ok1 || !ok2 {
			t.Fatalf("missing dataset row in unified sidebar: ok1=%v ok2=%v", ok1, ok2)
		}

		if sym := (unifiedSource{w1.unified}).Cell(r1).Symbol; sym != "star.fill" {
			t.Fatalf("w1 dataset symbol = %q, want star.fill", sym)
		}
		if sym := (unifiedSource{w2.unified}).Cell(r2).Symbol; sym != "star.fill" {
			t.Fatalf("w2 dataset symbol = %q, want star.fill", sym)
		}
	})
}

// P3-23: Late Copy All / Export sample-banner callbacks must not overwrite a
// switched or cleared pane, and EditorPane.askResync must stop when closed.
func TestP3_23_LateCopyExportSampleAndEditorAskResyncClosed(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	// 1. ResultsPane.copyAll detached before completion.
	var rp *ResultsPane
	onMain(t, func() {
		rp = newResultsPane(objc.Main)
		keepView(rp.View)
		rp.Notify = func(string) {}
		rp.Show(r)
		rp.copyAll(app.CopyTSV)
		rp.Reset()
	})
	waitMain(t, "results copyAll finishes", func() bool { return !copyBusy() })
	onMain(t, func() {
		if got := rp.SampleNote(); got != "" {
			t.Fatalf("expected empty SampleNote after late Results copyAll on reset pane, got %q", got)
		}
	})

	// 2. JSONPane.copyAll cleared before completion.
	var jp *JSONPane
	onMain(t, func() {
		jp = newJSONPane(nil, nil, nil, rp)
		jp.notifyHook = func(string) {}
		keepView(jp.View)
		jp.Update(r.Snapshot())
		jp.copyAll()
		jp.Update(app.RunSnapshot{})
	})
	waitMain(t, "json copyAll finishes", func() bool { return !copyBusy() })
	onMain(t, func() {
		if got := jp.SampleNote(); got != "" {
			t.Fatalf("expected empty SampleNote after late JSON copyAll on cleared pane, got %q", got)
		}
	})

	// 3. ExportTo switched/reset before completion.
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	cov := app.SnapshotCoverage(r.Snapshot())
	outPath := filepath.Join(t.TempDir(), "out.csv")
	onMain(t, func() {
		rel, err := r.Share(s.main, func(*app.Run) {})
		if err != nil {
			t.Fatal(err)
		}

		s.Results.ShowShared(r, rel)
		s.ExportTo(app.ExportSource{Run: r}, outPath, export.CSV, export.Options{}, &cov)
		s.Results.Reset()
	})
	waitMain(t, "export finishes", func() bool { return s.exportCancel == nil })
	onMain(t, func() {
		if got := s.Results.SampleNote(); got != "" {
			t.Fatalf("expected empty SampleNote after late Export on reset pane, got %q", got)
		}
	})

	// 4. EditorPane.askResync respects p.closed.
	onMain(t, func() {
		_ = s.Editor.Close()
		s.Editor.askResync("closed-doc")
	})
}
