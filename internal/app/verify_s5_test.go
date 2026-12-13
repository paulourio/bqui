package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

type gatedExplorerBackend struct {
	Backend
	dsStarted  chan struct{}
	dsRelease  chan struct{}
	tblStarted chan struct{}
	tblRelease chan struct{}
}

func (g *gatedExplorerBackend) ListDatasets(ctx context.Context, project string, all bool) ([]bq.Dataset, error) {
	if g.dsStarted != nil {
		select {
		case g.dsStarted <- struct{}{}:
		default:
		}
	}
	if g.dsRelease != nil {
		<-g.dsRelease
	}
	return g.Backend.ListDatasets(ctx, project, all)
}

func (g *gatedExplorerBackend) ListTables(ctx context.Context, ds bq.DatasetRef) ([]bq.TableEntry, error) {
	if g.tblStarted != nil {
		select {
		case g.tblStarted <- struct{}{}:
		default:
		}
	}
	if g.tblRelease != nil {
		<-g.tblRelease
	}
	return g.Backend.ListTables(ctx, ds)
}

// S5-1: Stale async loadDataset/loadProject callback after SetProjects (or
// Refresh) uses e.tree.Add(staleID, ...) == 0 (RootID!), overwriting e.info[0],
// setting e.state[RootID] = loaded, and injecting concrete shard KindTable
// nodes directly under RootID as top-level siblings of GCP projects.
func TestReproExplorerStaleLoadCorruptsRootAndInjectsShards(t *testing.T) {
	gate := &gatedExplorerBackend{
		Backend:    &FakeBackend{},
		tblStarted: make(chan struct{}, 1),
		tblRelease: make(chan struct{}),
	}
	// applied signals each posted callback once it has run on the UI loop.
	// The send never blocks the loop: the test drains the channel before
	// the callback it waits for.
	l := newUILoop(t)
	applied := make(chan struct{}, 16)
	signal := func() {
		select {
		case applied <- struct{}{}:
		default:
		}
	}
	e := NewExplorer(gate, func(fn func()) { l.post(func() { fn(); signal() }) }, l.changed)
	t.Cleanup(e.Close)

	l.do(func() { e.SetProjects([]string{"bigquery-public-data", FakeProject}) })
	pub := find(t, e, l, "bigquery-public-data", "", "")
	expandAndWait(t, e, l, pub)

	ga := find(t, e, l, "bigquery-public-data", "google_analytics_sample", "")
	l.do(func() { e.Expand(ga) })
	<-gate.tblStarted

	// While loadDataset(ga) is in flight, SetProjects refreshes the project list
	// (as happens on every launch when ListProjects finishes, or on UnpinProject).
	l.do(func() { e.SetProjects([]string{FakeProject}) })

	// Forget the callbacks that ran so far; the next one is ga's apply.
	for len(applied) > 0 {
		<-applied
	}

	close(gate.tblRelease)

	select {
	case <-applied:
	case <-time.After(5 * time.Second):
		t.Fatal("the stale load never posted its apply")
	}

	var (
		rootChildren []string
		rootInfo     ObjectInfo
		hasRootInfo  bool
		rootLoaded   bool
		staleLoaded  bool
	)
	l.do(func() {
		for _, cid := range e.Children(RootID) {
			n, _ := e.Tree().Node(cid)
			rootChildren = append(rootChildren, n.Kind.String()+":"+n.Title)
		}
		rootInfo, hasRootInfo = e.info[RootID]
		rootLoaded = e.state[RootID] == loaded
		staleLoaded = e.state[ga] == loaded
	})

	if len(rootChildren) != 1 || rootChildren[0] != "project:"+FakeProject {
		sample := rootChildren
		if len(sample) > 5 {
			sample = sample[:5]
		}
		t.Errorf("RootID children corrupted by stale loadDataset: count=%d (first 5=%v), want [project:%s]",
			len(rootChildren), sample, FakeProject)
	}
	if hasRootInfo {
		t.Errorf("e.info[RootID (0)] polluted with %+v, want none", rootInfo)
	}
	if rootLoaded || staleLoaded {
		t.Errorf("leaked loadState: e.state[RootID]==loaded:%v, e.state[stale ga=%d]==loaded:%v", rootLoaded, ga, staleLoaded)
	}
}

// S5-2: Sidecars.Remove leaves zombie path->ID bindings in memory (k.ids) and
// SQLite (file_identities), so (1) a brand-new Untitled-1.sql created at the
// same path inherits the trashed query's fileID, FileRuns, Snapshots, and
// OpensPastRun auto-loaded BigQuery results (even across restarts), and
// (2) Sidecars.Set(trashedID, ...) after Remove writes an orphaned .bqui.json
// file back onto disk.
func TestReproSidecarsRemoveZombieIdentityAndOrphanWrite(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(filepath.Join(dir, "libs"), "default")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lib.Close)

	sc := NewSidecars(db, quietLog())
	w, err := OpenWorkspace(WorkspaceOptions{
		DB:       db,
		Library:  lib,
		Sidecars: sc,
	})
	if err != nil {
		t.Fatal(err)
	}

	firstPath := w.Tab().File
	trashedID := w.FileID()
	if firstPath == "" || trashedID == "" {
		t.Fatalf("initial query missing: path=%q id=%q", firstPath, trashedID)
	}

	// Run a query on Untitled-1.sql so it has a fresh run by alice@example.com.
	now := time.Now()
	w.Finished(RunSnapshot{
		ID:      1,
		Kind:    RunKindQuery,
		SQL:     "SELECT 'secret_from_trashed_query'",
		State:   RunDone,
		Started: now.Add(-time.Minute),
		Elapsed: time.Second,
		Job:     &bq.JobRef{Project: "proj", Location: "US", JobID: "job_trashed_1"},
	}, "proj", trashedID)
	// Record user_email directly via RecordRun to avoid waiting on the async goroutine.
	if rerr := db.RecordRun(context.Background(), store.Run{
		Started:  now.Add(-30 * time.Second),
		Project:  "proj",
		JobID:    "job_trashed_2",
		Location: "US",
		SQL:      "SELECT 'secret_from_trashed_query'",
		State:    "done",
		Elapsed:  time.Second,
		FileID:   trashedID,
		FilePath: firstPath,
		User:     "alice@example.com",
	}); rerr != nil {
		t.Fatal(rerr)
	}

	// Trash Untitled-1.sql via Sidecars.Remove (exact UI trash flow).
	if rerr := sc.Remove(firstPath, func() error { return os.Remove(firstPath) }); rerr != nil {
		t.Fatal(rerr)
	}
	lib.Invalidate()

	// Defect Part A: Post-remove Sidecars.Set(trashedID) must not write an orphan .bqui.json.
	if serr := sc.Set(trashedID, SectionChart, []byte(`{"kind":"bar","x":"x"}`)); serr != nil && !errors.Is(serr, ErrNoQueryFile) {
		t.Fatal(serr)
	}
	waitSidecars(t, sc)
	orphanSidecar := store.SidecarPath(firstPath)
	if _, statErr := os.Stat(orphanSidecar); statErr == nil {
		t.Errorf("Sidecars.Set after Sidecars.Remove recreated orphan sidecar on disk at %s", orphanSidecar)
		_ = os.Remove(orphanSidecar)
	}

	// Defect Part B: Create a brand-new Untitled-1.sql (⌘N) in the same workbook.
	wb := filepath.Base(filepath.Dir(firstPath))
	created, err := w.NewQuery(wb, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if created.Path != firstPath {
		t.Fatalf("expected reused path %s, got %s", firstPath, created.Path)
	}
	newIDInSession := w.FileID()
	if newIDInSession == trashedID {
		t.Errorf("in-session NewQuery at %s inherited trashed query fileID %q", created.Path, trashedID)
	}

	runs, _, err := w.FileRuns(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if last, ok := LatestQueryRun(runs); ok {
		user, _ := w.RunUser(context.Background())
		if OpensPastRun(last, user, now) {
			t.Errorf("brand-new Untitled-1.sql inherited trashed query's runs (%d runs, job=%s) and OpensPastRun=true",
				len(runs), last.JobID)
		}
	}

	// Also verify cold restart (fresh Sidecars instance reading SQLite file_identities).
	w2, err := OpenWorkspace(WorkspaceOptions{
		DB:       db,
		Library:  lib,
		TabID:    "cold-window",
		Sidecars: NewSidecars(db, quietLog()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w2.Open(created.Path); err != nil {
		t.Fatal(err)
	}
	if w2.FileID() == trashedID {
		t.Errorf("after restart, SQLite file_identities still bound %s to trashed fileID %q", created.Path, trashedID)
	}
}

// S5-3: When a project is already loading when SetFilter places catalog search
// overlay nodes under it, loadProject completion calls e.tree.Clear(id) without
// re-placing active e.search hits or cleaning e.info/e.state/e.search maps.
func TestReproExplorerLoadWipesSearchOverlayAndLeaksMaps(t *testing.T) {
	gate := &gatedExplorerBackend{
		Backend:   seedBackend(),
		dsStarted: make(chan struct{}, 1),
		dsRelease: make(chan struct{}),
	}
	l := newUILoop(t)
	e := NewExplorer(gate, l.post, l.changed)
	t.Cleanup(e.Close)

	done := make(chan SearchStatus, 16)
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"ordr": {
			// "ordr" is NOT a substring of "orders", so only catalog search overlay keeps it visible!
			// d2 is in p1's listing and stays unloaded, so the hit is placed again after the load
			// (a dataset the listing lacks would not be: TestExplorerSearchHitsStayOutOfLoadedListings).
			{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d2", Name: "orders", TableType: catalog.TableTypeTable},
		},
	}}

	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	p1 := find(t, e, l, "p1", "", "")
	// Start async loadProject(p1).
	l.do(func() { e.Expand(p1) })
	<-gate.dsStarted

	// While loadProject(p1) is in flight, user searches "ordr"; catalog search places p1.sales.orders.
	l.do(func() { e.SetFilter("ordr") })
	if st := waitSearch(t, done); st.Matches != 1 {
		t.Fatalf("matches = %d, want 1", st.Matches)
	}
	_ = find(t, e, l, "p1", "d2", "orders")

	// Now loadProject(p1) finishes and applies on UI loop.
	close(gate.dsRelease)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		l.do(func() { ok = e.Loaded(p1) })
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	var foundAfterLoad bool
	l.do(func() { _, foundAfterLoad = e.Find("p1", "d2", "orders") })
	if !foundAfterLoad {
		t.Errorf("active catalog search hit p1.d2.orders vanished when in-flight loadProject(p1) completed while filter %q remained active", "ordr")
	}

	// Now clear the filter and inspect Explorer internal maps for permanently leaked zombie node IDs.
	var orphanInfo, orphanAdded, orphanHolders int
	l.do(func() {
		e.SetFilter("")
		for id := range e.info {
			if _, ok := e.tree.Node(id); !ok {
				orphanInfo++
			}
		}
		orphanAdded = len(e.search.added)
		orphanHolders = len(e.search.holders)
	})
	if orphanInfo > 0 || orphanAdded > 0 || orphanHolders > 0 {
		t.Errorf("leaked Explorer maps after SetFilter(\"\"): orphan e.info=%d, e.search.added=%d, e.search.holders=%d (all want 0)",
			orphanInfo, orphanAdded, orphanHolders)
	}
}

// S5-4: Shard-group catalog search defects:
// (a) Filtering a loaded dataset with date-sharded tables by a digit-bearing
// term (e.g. "ga_sessions_20170801") injects a duplicate concrete table node
// directly under the dataset alongside the existing shard inside ga_sessions_.
// (b) In an unloaded dataset, a SearchKindShardGroup hit creates an empty
// KindShardGroup node where Expandable(id)==true, yet Expand(id) is a no-op.
func TestReproExplorerShardSearchDuplicatesAndBrokenDisclosure(t *testing.T) {
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"ga_sessions_20170801": {
			{
				Kind:      catalog.SearchKindTable,
				Project:   "bigquery-public-data",
				Dataset:   "google_analytics_sample",
				Name:      "ga_sessions_20170801",
				TableType: catalog.TableTypeTable,
			},
		},
		"sessgrp": {
			{
				Kind:        catalog.SearchKindShardGroup,
				Project:     "bigquery-public-data",
				Dataset:     "unloaded_ds",
				Name:        "events_",
				NewestShard: "events_20260503",
				ShardCount:  3,
			},
		},
	}}

	e, l := newTestExplorer(t, &FakeBackend{})
	done := make(chan SearchStatus, 16)
	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"bigquery-public-data"})
	})

	// Part (b): Unloaded dataset shard-group hit reports Expandable==true but Expand does nothing.
	l.do(func() { e.SetFilter("sessgrp") })
	waitSearch(t, done)
	grpHit := find(t, e, l, "bigquery-public-data", "unloaded_ds", "events_")

	var expandableBefore, expandableAfter bool
	var childCountAfter int
	l.do(func() {
		expandableBefore = e.Expandable(grpHit)
		e.Expand(grpHit)
		expandableAfter = e.Expandable(grpHit)
		childCountAfter = len(e.Children(grpHit))
	})
	if expandableBefore && childCountAfter == 0 {
		t.Errorf("unloaded shard-group search hit has Expandable=%v (after Expand=%v) with %d children: broken empty disclosure triangle",
			expandableBefore, expandableAfter, childCountAfter)
	}

	// Part (a): Expand project + google_analytics_sample, then filter by "ga_sessions_20170801".
	l.do(func() { e.SetFilter("") })
	pub := find(t, e, l, "bigquery-public-data", "", "")
	expandAndWait(t, e, l, pub)
	ga := find(t, e, l, "bigquery-public-data", "google_analytics_sample", "")
	expandAndWait(t, e, l, ga)

	l.do(func() { e.SetFilter("ga_sessions_20170801") })
	waitSearch(t, done)

	var matchingNodes []string
	l.do(func() {
		for _, dsChild := range e.Children(ga) {
			n, _ := e.Tree().Node(dsChild)
			if n.Title == "ga_sessions_20170801" {
				matchingNodes = append(matchingNodes, "dataset-direct:"+n.Title)
			}
			for _, grand := range e.Children(dsChild) {
				gn, _ := e.Tree().Node(grand)
				if gn.Title == "ga_sessions_20170801" {
					matchingNodes = append(matchingNodes, "inside-group("+n.Title+"):"+gn.Title)
				}
			}
		}
	})
	if len(matchingNodes) > 1 {
		t.Errorf("duplicate concrete shard nodes under loaded dataset: %v (want 1 canonical node)", matchingNodes)
	}
}

// S5-5: Workspace.Open / Finished / Draft lifecycle bugs:
// (a) Workspace.Open never clears w.tab.LastJob, and Workspace.Finished for a
// parked background query A overwrites Query B's LastJob and resurrects an
// aborted SessionID after SetSessionMode(false) -> SetSessionMode(true).
// (b) Flush() lacks a w.draft != nil check, so when w.pending is set across
// OpenDraft's unlocked Flush(), Flush() writes the unedited draft to SQLite
// tabs (File: "", SQL: draftSQL) and relaunch materializes it as Untitled-N.sql!
func TestReproWorkspaceFinishedAndDraftPersistenceBugs(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(filepath.Join(dir, "libs"), "default")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lib.Close)

	w, err := OpenWorkspace(WorkspaceOptions{
		DB:      db,
		Library: lib,
		TabID:   "win-1",
		Delay:   time.Hour, // deterministic timer control
	})
	if err != nil {
		t.Fatal(err)
	}
	wb := w.Workbook()
	qAPath := w.Tab().File
	qAID := w.FileID()

	qB, err := w.NewQuery(wb, "SELECT 'query B'")
	if err != nil {
		t.Fatal(err)
	}

	// Start in Query A with SessionMode on; suppose Query A started in session "sess_aborted_1".
	if _, oerr := w.Open(qAPath); oerr != nil {
		t.Fatal(oerr)
	}
	w.SetSessionMode(true)

	// User switches to Query B, ends the old session, and turns SessionMode back on for a fresh session.
	if _, oerr := w.Open(qB.Path); oerr != nil {
		t.Fatal(oerr)
	}
	w.SetSessionMode(false) // ends session
	w.SetSessionMode(true)  // wants a fresh session (SessionID == "")

	// Now parked Query A finishes in the background!
	w.Finished(RunSnapshot{
		ID:      10,
		Kind:    RunKindQuery,
		SQL:     "SELECT 'query A'",
		State:   RunDone,
		Started: time.Now(),
		Job:     &bq.JobRef{Project: "p", Location: "US", JobID: "job_from_A"},
		Result:  &bq.QueryResult{SessionID: "sess_aborted_1"},
	}, "p", qAID)

	if gotLast := w.Tab().LastJob; gotLast != "" {
		t.Errorf("Query B's Tab().LastJob overwritten by parked Query A's background completion: got %q, want \"\"", gotLast)
	}
	if _, gotSess := w.SessionMode(); gotSess == "sess_aborted_1" {
		t.Errorf("Workspace.Finished resurrected old/aborted SessionID %q into fresh session mode", gotSess)
	}

	// Switch to a brand-new Query C: Open() also leaks LastJob onto Query C!
	qC, err := w.NewQuery(wb, "SELECT 'query C'")
	if err != nil {
		t.Fatal(err)
	}
	if gotLast := w.Tab().LastJob; gotLast != "" {
		t.Errorf("freshly created Query C (%s) inherited stale Tab().LastJob = %q", filepath.Base(qC.Path), gotLast)
	}

	// Part (b): Pure black-box concurrency reproduction (zero unexported fields):
	// OpenDraft calls w.Flush() OUTSIDE w.mu before acquiring w.mu to install w.draft.
	// During Flush()'s unlocked SQLite transaction, a concurrent Workspace.Finished
	// (or EditedDoc) sets w.pending=true, cursorOnly=false; OpenDraft fails to
	// clear w.pending, and Flush() lacks a w.draft != nil guard, persisting the
	// unedited draft to SQLite tabs and materializing it on relaunch!
	persistedDraft := false
	nBefore := len(libraryFiles(t, lib))
	for attempt := range 30 {
		if _, oerr := w.Open(qC.Path); oerr != nil {
			t.Fatal(oerr)
		}
		w.Moved(attempt+1, 1) // ensures OpenDraft's pre-Flush performs a real SQLite write while unlocked

		stop := make(chan struct{})
		doneBg := make(chan struct{})
		go func() {
			defer close(doneBg)
			for {
				select {
				case <-stop:
					return
				default:
					w.SetSessionMode(true)
					runtime.Gosched()
				}
			}
		}()

		if derr := w.OpenDraft(bq.JobRef{Project: "p", Location: "US", JobID: "draft_99"}, wb, "SELECT 'unkept_draft_sql'", time.Now()); derr != nil {
			close(stop)
			<-doneBg
			t.Fatal(derr)
		}
		close(stop)
		<-doneBg

		// Quit flushes pending workspace state; draft was NEVER edited, saved, or run.
		if ferr := w.Flush(); ferr != nil {
			t.Fatal(ferr)
		}

		tabs, terr := db.Tabs(context.Background())
		if terr == nil {
			for _, tb := range tabs {
				if tb.ID == "win-1" && strings.Contains(tb.SQL, "unkept_draft_sql") {
					persistedDraft = true
				}
			}
		}
		if persistedDraft {
			break
		}
	}

	wRelaunch, err := OpenWorkspace(WorkspaceOptions{
		DB:      db,
		Library: lib,
		TabID:   "win-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	nAfter := len(libraryFiles(t, lib))
	if persistedDraft || strings.Contains(wRelaunch.Tab().SQL, "unkept_draft_sql") || nAfter > nBefore {
		t.Errorf("OpenDraft/Flush race persisted unmaterialized draft to SQLite tabs; relaunch restored File=%q SQL=%q and query count grew %d -> %d",
			filepath.Base(wRelaunch.Tab().File), strings.TrimSpace(wRelaunch.Tab().SQL), nBefore, nAfter)
	}
}

// S5-6: Multi-window Workspace.Sibling creates a private snapshotWriter not
// waited on by the primary workspace's FinishSnapshots on quit.
func TestReproSiblingSnapshotIsolationDropOnQuit(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}

	lib, err := store.OpenLibrary(filepath.Join(dir, "libs"), "default")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lib.Close)

	primary, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, TabID: "w-1"})
	if err != nil {
		t.Fatal(err)
	}
	sib, err := primary.Sibling("w-2", primary.Workbook())
	if err != nil {
		t.Fatal(err)
	}

	if primary.snaps == sib.snaps {
		t.Fatal("expected distinct snapshotWriters to test quit drain")
	}

	// Hold sib's snapshot writer briefly while primary.FinishSnapshots runs (as main_darwin.go WillTerminate does).
	unblock := make(chan struct{})
	origWrite := sib.snaps.write
	sib.snaps.write = func(j snapshotJob) error {
		<-unblock
		return origWrite(j)
	}

	sib.Edited("SELECT 'window 2 important snapshot'", 0, 0)
	if serr := sib.Save(); serr != nil {
		t.Fatal(serr)
	}
	if serr := sib.SnapshotSaved(); serr != nil {
		t.Fatal(serr)
	}

	// Quit sequence in cmd/bqui/main_darwin.go:247-253 calls ONLY primary.FinishSnapshots, then closes DB!
	done := make(chan struct{})
	go func() {
		time.Sleep(30 * time.Millisecond)
		close(unblock)
		close(done)
	}()

	primary.FinishSnapshots(time.Second) // returns immediately without waiting for sib!
	_ = db.Close()
	<-done

	// Reopen DB and check whether window 2's snapshot survived quit.
	db2, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	snaps, err := db2.Snapshots(context.Background(), sib.FileID(), 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) == 0 {
		t.Errorf("secondary window's queued snapshot was dropped on quit because primary.FinishSnapshots did not drain Sibling snapshotWriter before closeDB()")
	}
}

// S5-7: Canonical-source divergence across bundled docs (bqui.Docs) and
// app.Commands / app.DefaultKeymap.
func TestReproBundledDocsAndCommandMetadataDivergence(t *testing.T) {
	kmOn := DefaultKeymap(Tabs{Lineage: true})
	cmd5, _, ok5 := lookup(t, kmOn, "ctrl+cmd+5", 0)
	cmd6, _, ok6 := lookup(t, kmOn, "ctrl+cmd+6", 0)
	if !ok5 || !ok6 {
		t.Fatalf("missing ctrl+cmd+5/6 bindings: ok5=%v ok6=%v", ok5, ok6)
	}

	settingsDoc, err := bqui.Docs.ReadFile("docs/settings.md")
	if err != nil {
		t.Fatal(err)
	}
	kbDoc, err := bqui.Docs.ReadFile("docs/keybindings.md")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(settingsDoc), "Execution Details moves to ⌃⌘5") && cmd5 != "bqui.showExecutionDetails" {
		t.Errorf("bundled docs/settings.md claims \"Execution Details moves to ⌃⌘5\" with Lineage on, but DefaultKeymap binds ⌃⌘5=%q and ⌃⌘6=%q",
			cmd5, cmd6)
	}

	var cmdWorkbooksTitle string
	for _, c := range Commands {
		if c.ID == "bqui.showWorkbooks" {
			cmdWorkbooksTitle = c.Title
		}
	}
	if cmdWorkbooksTitle != "Folders" && strings.Contains(string(kbDoc), "| `bqui.showWorkbooks` | View > Sidebar > Folders") {
		t.Errorf("app.Commands titles bqui.showWorkbooks %q (emitted in KeybindingsTemplate), whereas menus and docs/keybindings.md title it \"Folders\"",
			cmdWorkbooksTitle)
	}
}

// S5-8: Keymap.Lookup unconditionally returns editor=true for conditional
// Monaco rules ("when"), shadowing unconditional bqui.* bindings on the same
// key in CtxEditor even when Monaco's condition is false.
func TestReproKeymapConditionalEditorRuleShadowsBquiCommand(t *testing.T) {
	km, warnings := resolve(t, `[
		{"key": "cmd+r", "command": "bqui.run"},
		{"key": "cmd+r", "command": "acceptSelectedSuggestion", "when": "suggestWidgetVisible"}
	]`)
	if len(warnings) > 0 {
		t.Fatalf("unexpected keybinding warnings: %v", warnings)
	}

	cmd, editor, ok := lookup(t, km, "cmd+r", CtxEditor|CtxTextInput)
	if ok && editor {
		t.Errorf("Keymap.Lookup(cmd+r, CtxEditor) returned (cmd=%q, editor=true) for conditional Monaco rule (when=\"suggestWidgetVisible\"), preventing bqui.run from ever running in the editor when suggestWidgetVisible is false",
			cmd)
	}
}

// S5-9: SetUserKeys corrupts valid multi-line TOML strings on disk (silently
// injecting keys inside """...""" with err == nil!) and breaks multi-line values.
func TestReproSetUserKeysCorruptsMultilineTOML(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	initial := `[ui.compose]
prompt = """
[context]
Always use GoogleSQL.
"""
agent = "codex"
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Saving Settings with agent="codex" finds "[context]" inside """...""",
	// mistakes it for the end of [ui.compose], and injects `agent = "codex"`
	// INSIDE prompt = """...""" while checkKeys returns nil!
	err := SetUserKeys(cfgPath, "ui.compose", []UserKey{{Name: "agent", Value: "codex"}})
	if err != nil {
		t.Errorf("SetUserKeys failed on valid TOML file with multiline string: %v", err)
	}

	afterBytes, rerr := os.ReadFile(cfgPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var parsed struct {
		UI struct {
			Compose struct {
				Prompt string `toml:"prompt"`
				Agent  string `toml:"agent"`
			} `toml:"compose"`
		} `toml:"ui"`
	}
	if _, derr := toml.Decode(string(afterBytes), &parsed); derr != nil {
		t.Fatalf("corrupted TOML on disk: %v\n%s", derr, afterBytes)
	}
	wantPrompt := "[context]\nAlways use GoogleSQL.\n"
	if parsed.UI.Compose.Prompt != wantPrompt {
		t.Errorf("SetUserKeys silently corrupted multiline string in config.toml (err=%v)!\ngot prompt:  %q\nwant prompt: %q\nfile now:\n%s",
			err, parsed.UI.Compose.Prompt, wantPrompt, afterBytes)
	}

	// Part B: Updating a key that currently holds a valid multiline basic string leaves trailing `"""` dangling.
	cfgPath2 := filepath.Join(dir, "config2.toml")
	initial2 := "[ui.usage]\ncurrency_symbol = \"\"\"\n$\"\"\"\n"
	if err := os.WriteFile(cfgPath2, []byte(initial2), 0o600); err != nil {
		t.Fatal(err)
	}
	if err2 := SetUserKeys(cfgPath2, "ui.usage", []UserKey{{Name: "currency_symbol", Value: "€"}}); err2 != nil {
		t.Errorf("SetUserKeys rejected valid TOML file when replacing a multiline basic string key: %v", err2)
	}
	_ = slices.Contains([]string(nil), "")
}
