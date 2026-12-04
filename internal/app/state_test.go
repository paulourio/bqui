package app

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/store"
)

func openStateDB(t *testing.T) *store.DB {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	return db
}

func mustOpenState(t *testing.T, db *store.DB, skip bool) *State {
	t.Helper()

	s, err := OpenState(StateOptions{DB: db, Skip: skip, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// win is the window the single-window tests use.
const win = store.FirstWindow

func fullLayout() store.UIState {
	return store.UIState{
		Sidebar: "workbooks", BottomTab: "plan",
		Inspected: &store.ObjectKey{Kind: "table", Project: "p", Dataset: "d", Name: "t"},
		Expanded:  []string{"p", "p.d"}, Results: &store.ResultsRef{Project: "p", JobID: "j"},
	}
}

func TestStateRestoresAfterACleanLaunch(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	if s.Mode() != RestoreAll || s.Window(win).Launch().Sidebar != "" {
		t.Fatalf("first launch: mode %v, layout %+v", s.Mode(), s.Window(win).Launch())
	}

	s.Started()
	s.Window(win).UpdateUI(func(u *store.UIState) { *u = fullLayout() })
	s.Window(win).SetViewState("file-1", `{"scrollTop":120}`)
	s.Window(win).SetViewState("", "ignored")

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	s2 := mustOpenState(t, db, false)
	got := s2.Window(win).Launch()

	if s2.Mode() != RestoreAll || got.Sidebar != "workbooks" || got.Results == nil || len(got.Expanded) != 2 || got.Inspected == nil {
		t.Fatalf("relaunch: mode %v, layout %+v", s2.Mode(), got)
	}

	if v := s2.Window(win).ViewState("file-1"); v != `{"scrollTop":120}` {
		t.Fatalf("view state = %q", v)
	}
}

func TestStateSkipsUnchangedWrites(t *testing.T) {
	db := openStateDB(t)
	s := mustOpenState(t, db, false)

	s.Window(win).UpdateUI(func(u *store.UIState) { u.BottomTab = "json" })
	_ = s.Flush()
	s.Window(win).UpdateUI(func(u *store.UIState) { u.BottomTab = "json" }) // same value
	s.Window(win).SetViewState("f", "a")
	s.Window(win).SetViewState("f", "a") // same value
	_ = s.Flush()
	_ = s.Flush() // nothing pending

	if n, err := s.Writes(); n != 2 || err != nil {
		t.Fatalf("writes = %d, %v; want 2 (layout, then one view state)", n, err)
	}
}

func TestStateSafeModeAfterAnUnfinishedLaunch(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	s.Started()
	s.Window(win).UpdateUI(func(u *store.UIState) { *u = fullLayout() })
	s.Window(win).SetViewState("f", "v")
	_ = s.Flush()

	// This launch crashes before Started.
	mustOpenState(t, db, false)

	s3 := mustOpenState(t, db, false)
	got := s3.Window(win).Launch()

	if s3.Mode() != RestoreSafe {
		t.Fatalf("mode = %v, want RestoreSafe", s3.Mode())
	}

	if got.Results != nil || got.Inspected != nil || got.Expanded != nil || got.Sidebar != "workbooks" || got.BottomTab != "plan" {
		t.Fatalf("safe layout = %+v; want panes kept, data-loading parts dropped", got)
	}

	if v := s3.Window(win).ViewState("f"); v != "" {
		t.Errorf("safe mode restored a view state: %q", v)
	}

	// The saved layout is kept for when the launch succeeds.
	if u := s3.Window(win).UI(); u.Results == nil {
		t.Error("safe mode forgot the saved results")
	}

	s3.Started()

	if s4 := mustOpenState(t, db, false); s4.Mode() != RestoreAll || s4.Window(win).Launch().Results == nil {
		t.Errorf("after a good launch: mode %v, layout %+v", s4.Mode(), s4.Window(win).Launch())
	}
}

func TestStateSkipAndReset(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	s.Started()
	s.Window(win).UpdateUI(func(u *store.UIState) { *u = fullLayout() })
	s.Window(win).SetViewState("f", "v")
	_ = s.Flush()

	skipped := mustOpenState(t, db, true)
	if skipped.Mode() != RestoreNone || skipped.Window(win).Launch().Sidebar != "" || skipped.Window(win).UI().Sidebar != "" || skipped.Window(win).ViewState("f") != "" {
		t.Fatalf("skip: mode %v, launch %+v, ui %+v", skipped.Mode(), skipped.Window(win).Launch(), skipped.Window(win).UI())
	}

	skipped.Started()

	s2 := mustOpenState(t, db, false)
	if err := s2.Reset(); err != nil {
		t.Fatal(err)
	}

	if s2.Window(win).UI().Sidebar != "" || s2.Window(win).ViewState("f") != "" {
		t.Fatalf("reset kept state: %+v", s2.Window(win).UI())
	}

	if s3 := mustOpenState(t, db, false); s3.Window(win).Launch().Sidebar != "" || s3.Window(win).ViewState("f") != "" {
		t.Fatalf("reset did not reach the database: %+v", s3.Window(win).Launch())
	}
}

// Resetting the interface returns every window's layout to its defaults
// but keeps, per window, the inspected object, the results and the open
// query's view state, along with the window order and the key window.
func TestStateResetInterfaceKeepsWhatIsShown(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	s.Started()

	const second = "w2"

	full := fullLayout()
	full.InspectorTab = "preview"
	Zoom{Editor: 2, Results: -1}.Save(&full)
	s.Window(win).UpdateUI(func(u *store.UIState) { *u = full })
	s.Window(win).SetViewState("open", "cursor-open")
	s.Window(win).SetViewState("other", "cursor-other")

	other := fullLayout()
	other.Inspected = &store.ObjectKey{Kind: "view", Project: "p", Dataset: "d", Name: "v"}
	other.Results = &store.ResultsRef{Project: "p", JobID: "j2"}
	s.Window(second).UpdateUI(func(u *store.UIState) { *u = other })
	s.Window(second).SetViewState("q2", "cursor-q2")

	// w2 is listed first (added last) and is the key window; rebuilding the
	// layout from the end would make the first window key on its own.
	s.mu.Lock()
	s.layout.Key = second
	s.mu.Unlock()
	_ = s.Flush()

	s2 := mustOpenState(t, db, false)
	s2.Started()

	if err := s2.ResetInterface([]OpenFile{{win, "open"}, {second, "q2"}}); err != nil {
		t.Fatal(err)
	}

	_ = s2.Flush()

	for name, st := range map[string]*State{"in memory": s2, "relaunched": mustOpenState(t, db, false)} {
		for id, want := range map[string]store.UIState{win: full, second: other} {
			w := st.Window(id)

			u := w.UI()
			if name == "relaunched" {
				u = w.Launch()
			}

			if u.Sidebar != "" || u.BottomTab != "" || len(u.Expanded) != 0 || u.EditorZoom != 0 || u.ResultsZoom != 0 {
				t.Errorf("%s %s: layout not reset: %+v", name, id, u)
			}

			if u.Inspected == nil || *u.Inspected != *want.Inspected || u.InspectorTab != want.InspectorTab {
				t.Errorf("%s %s: inspector not kept: %+v / %q", name, id, u.Inspected, u.InspectorTab)
			}

			if u.Results == nil || *u.Results != *want.Results {
				t.Errorf("%s %s: results not kept: %+v", name, id, u.Results)
			}
		}

		if st.Window(win).ViewState("open") != "cursor-open" || st.Window(win).ViewState("other") != "" ||
			st.Window(second).ViewState("q2") != "cursor-q2" {
			t.Errorf("%s: view states open %q, other %q, q2 %q", name,
				st.Window(win).ViewState("open"), st.Window(win).ViewState("other"), st.Window(second).ViewState("q2"))
		}
	}

	s2.mu.Lock()
	order := []string{}
	for _, w := range s2.layout.Windows {
		order = append(order, w.ID)
	}
	key := s2.layout.Key
	s2.mu.Unlock()

	if fmt.Sprint(order) != "["+second+" "+win+"]" || key != second {
		t.Errorf("order %v, key %q; want [%s %s], %q", order, key, second, win, second)
	}

	// No open query: every view state goes.
	if err := s2.ResetInterface([]OpenFile{{win, ""}}); err != nil || s2.Window(win).ViewState("open") != "" {
		t.Errorf("no open query: err %v, open view %q", err, s2.Window(win).ViewState("open"))
	}
}

func TestStateCapsRestoredExpansion(t *testing.T) {
	keys := make([]string, maxExpanded+10)
	for i := range keys {
		keys[i] = "p" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}

	got := launchState(store.UIState{Expanded: keys}, RestoreAll)
	if len(got.Expanded) != maxExpanded {
		t.Fatalf("restored %d keys, want %d", len(got.Expanded), maxExpanded)
	}
}

// Zoom levels load no data, so a safe launch keeps them; a launch from the
// default layout returns every pane to Actual Size.
func TestStateRestoresZoom(t *testing.T) {
	saved := store.UIState{Results: &store.ResultsRef{Project: "p", JobID: "j"}}
	Zoom{Editor: 2, Results: -1, Preview: 3}.Save(&saved)

	for mode, want := range map[RestoreMode]Zoom{
		RestoreAll:  {Editor: 2, Results: -1, Preview: 3},
		RestoreSafe: {Editor: 2, Results: -1, Preview: 3},
		RestoreNone: {},
	} {
		if got := ZoomOf(launchState(saved, mode)); got != want {
			t.Errorf("mode %v: zoom %+v, want %+v", mode, got, want)
		}
	}
}

func TestStateWithoutDatabase(t *testing.T) {
	s, err := OpenState(StateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	s.Window(win).UpdateUI(func(u *store.UIState) { u.Sidebar = "workbooks" })
	s.Window(win).SetViewState("f", "v")

	if err := s.Flush(); err != nil || s.Window(win).UI().Sidebar != "workbooks" || s.Window(win).ViewState("f") != "v" {
		t.Fatalf("in-memory state: %+v %v", s.Window(win).UI(), err)
	}

	s.Started()
}

func TestStateWindowFrames(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	s.Started()

	splits := store.Splits{Sidebar: 250, Inspector: 400, Editor: 380, SidebarCollapsed: true}
	s.Window(win).SetFrame("10 20 1200 700 0 0 1728 1080", splits)
	_ = s.Flush()

	frame, got := mustOpenState(t, db, false).Window(win).LaunchFrame()
	if frame != "10 20 1200 700 0 0 1728 1080" || got == nil || *got != splits {
		t.Fatalf("relaunch frame %q, splits %+v", frame, got)
	}

	// Control: a launch from the default layout restores neither.
	if frame, got := mustOpenState(t, db, true).Window(win).LaunchFrame(); frame != "" || got != nil {
		t.Errorf("skip: frame %q, splits %+v", frame, got)
	}
}

// TestStateUpgradesAVersion1Layout opens a layout saved before windows had
// entries: its panes become the first window's, the launch reads frames
// from AppKit's autosave once, and the first flush writes version 2.
func TestStateUpgradesAVersion1Layout(t *testing.T) {
	db := openStateDB(t)
	ctx := t.Context()

	if err := db.SetMeta(ctx, "ui_state", `{"sidebar":"workbooks","bottomTab":"plan"}`); err != nil {
		t.Fatal(err)
	}

	s := mustOpenState(t, db, false)
	if !s.FromAutosave() || s.Window(win).Launch().Sidebar != "workbooks" || s.Window(win).Launch().BottomTab != "plan" {
		t.Fatalf("v1 launch: autosave %v, layout %+v", s.FromAutosave(), s.Window(win).Launch())
	}

	s.Started()

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	if l, v1, err := db.LoadLayout(ctx); err != nil || v1 || len(l.Windows) != 1 || l.Windows[0].UI.Sidebar != "workbooks" {
		t.Fatalf("after the first flush: %+v, v1 %v, %v", l, v1, err)
	}

	// Control: the next launch reads version 2 and leaves autosave alone.
	if s2 := mustOpenState(t, db, false); s2.FromAutosave() {
		t.Error("a version 2 layout asked for AppKit's autosave")
	}
}

// TestStateViewStatesPerWindow keeps each window's view state of a file;
// after a relaunch a window without one gets the newest another saved.
func TestStateViewStatesPerWindow(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	s.Started()
	s.Window("a").SetViewState("f", "from a")
	_ = s.Flush()
	s.Window("b").SetViewState("f", "from b")
	_ = s.Flush()

	if a, b := s.Window("a").ViewState("f"), s.Window("b").ViewState("f"); a != "from a" || b != "from b" {
		t.Fatalf("this session: a %q, b %q", a, b)
	}

	s2 := mustOpenState(t, db, false)
	for w, want := range map[string]string{"a": "from a", "b": "from b", "c": "from b"} {
		if got := s2.Window(w).ViewState("f"); got != want {
			t.Errorf("relaunch, window %s: %q, want %q", w, got, want)
		}
	}
}

// TestStateKeepsAtMostMaxWindows adds one window more than the bound; the
// window being updated always keeps its entry.
func TestStateKeepsAtMostMaxWindows(t *testing.T) {
	s, err := OpenState(StateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	for i := range store.MaxLayoutWindows + 1 {
		s.Window(fmt.Sprint("w", i)).UpdateUI(func(u *store.UIState) { u.Sidebar = "workbooks" })
	}

	s.mu.Lock()
	n := len(s.layout.Windows)
	_, newest := s.layout.Window(fmt.Sprint("w", store.MaxLayoutWindows))
	s.mu.Unlock()

	if n != store.MaxLayoutWindows || !newest {
		t.Errorf("%d windows kept (newest kept: %v), want %d", n, newest, store.MaxLayoutWindows)
	}
}

func TestObjectKeysAndResultsRefs(t *testing.T) {
	for _, o := range []ObjectInfo{
		{Kind: KindProject, Project: "p"},
		{Kind: KindDataset, Project: "p", Dataset: "d"},
		{Kind: KindView, Project: "example.com:p", Dataset: "d", Name: "v"},
		{Kind: KindModel, Project: "p", Dataset: "d", Name: "m"},
	} {
		k, ok := ObjectKeyOf(o)
		back, ok2 := ObjectFromKey(k)

		if !ok || !ok2 || back.Kind != o.Kind || back.FullID() != o.FullID() {
			t.Errorf("%+v → %+v → %+v (%v %v)", o, k, back, ok, ok2)
		}
	}

	if _, ok := ObjectKeyOf(ObjectInfo{Kind: KindShardGroup, Project: "p", Dataset: "d", Name: "events_"}); ok {
		t.Error("shard groups cannot be restored on their own")
	}

	if _, ok := ObjectFromKey(store.ObjectKey{Kind: "nonsense", Project: "p"}); ok {
		t.Error("unknown kinds must not parse")
	}

	job := &bq.JobRef{Project: "p", Location: "EU", JobID: "j1"}
	if r, ok := ResultsRefOf(RunSnapshot{Kind: "query", State: RunDone, Job: job}, "f1"); !ok || r.JobID != "j1" || r.Location != "EU" || r.FileID != "f1" {
		t.Errorf("query ref = %+v %v", r, ok)
	}

	if _, ok := ResultsRefOf(RunSnapshot{Kind: "query", State: RunFailed, Job: job}, "f1"); ok {
		t.Error("failed runs are not reopened")
	}

	table := &bq.TableRef{Project: "p", Dataset: "d", Table: "t"}
	if r, ok := ResultsRefOf(RunSnapshot{Kind: "preview", State: RunDone, ResultTable: table}, "f1"); !ok || r.JobID != "" || r.Table != "t" || r.FileID != "" {
		t.Errorf("preview ref = %+v %v", r, ok)
	}
}

// The chart palette is an app preference: it survives a relaunch, also a
// Shift (skip) launch, and Reset (both reset paths) returns it to Tableau
// 10 on disk; an unknown stored name reads as Tableau 10.
func TestStateChartPalette(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	if s.ChartPalette() != colorscale.Tableau10 {
		t.Fatalf("default palette %v", s.ChartPalette())
	}

	s.SetChartPalette(colorscale.OkabeIto)

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	if got := mustOpenState(t, db, true).ChartPalette(); got != colorscale.OkabeIto {
		t.Fatalf("relaunched (Shift) with palette %v", got)
	}

	if err := mustOpenState(t, db, false).Reset(); err != nil {
		t.Fatal(err)
	}

	if got := mustOpenState(t, db, false).ChartPalette(); got != colorscale.Tableau10 {
		t.Fatalf("palette %v after Reset", got)
	}

	if err := db.SetMeta(t.Context(), chartPaletteKey, "no-such-palette"); err != nil {
		t.Fatal(err)
	}

	if got := mustOpenState(t, db, false).ChartPalette(); got != colorscale.Tableau10 {
		t.Fatalf("unknown stored palette read as %v", got)
	}
}

// TestResultsRefFileIDRoundTrip saves the shown results with and without
// their query file, and reads a layout saved before the field existed.
func TestResultsRefFileIDRoundTrip(t *testing.T) {
	for _, ref := range []store.ResultsRef{
		{Project: "p", Location: "EU", JobID: "j", FileID: "f1"},
		{Project: "p", Location: "EU", JobID: "j"},
	} {
		l := store.Layout{Version: store.LayoutVersion, Key: store.FirstWindow, Windows: []store.WindowLayout{
			{ID: store.FirstWindow, UI: store.UIState{Results: &ref}},
		}}

		enc, err := store.EncodeLayout(l)
		if err != nil {
			t.Fatal(err)
		}

		if strings.Contains(string(enc), "fileId") != (ref.FileID != "") {
			t.Errorf("%+v encodes as %s", ref, enc)
		}

		got, _, err := store.DecodeLayout(enc)
		if err != nil || got.Windows[0].UI.Results == nil || *got.Windows[0].UI.Results != ref {
			t.Errorf("%+v round trip: %+v, %v", ref, got, err)
		}
	}

	old := `{"version":` + strconv.Itoa(store.LayoutVersion) + `,"key":"main","windows":[{"id":"main","ui":{"results":{"project":"p","location":"EU","jobId":"j"}}}]}`

	got, _, err := store.DecodeLayout([]byte(old))
	if err != nil || got.Windows[0].UI.Results == nil || *got.Windows[0].UI.Results != (store.ResultsRef{Project: "p", Location: "EU", JobID: "j"}) {
		t.Errorf("old record: %+v, %v", got, err)
	}
}

// TestStateViewsBoundRemoveWindowAndClose verifies P3-02:
// (1) in-memory views stay capped at maxViewStates;
// (2) RemoveWindow deletes view states belonging to the removed window;
// (3) Close stops the debounce timer and flushes synchronously before DB close.
func TestStateViewsBoundRemoveWindowAndClose(t *testing.T) {
	// 1. Cap in-memory views at maxViewStates.
	sMem, err := OpenState(StateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	for i := range maxViewStates + 25 {
		sMem.Window("w1").SetViewState(fmt.Sprintf("f-%d", i), fmt.Sprintf("v-%d", i))
	}

	sMem.mu.Lock()
	gotViews, gotOrder := len(sMem.views), len(sMem.viewOrder)
	sMem.mu.Unlock()

	if gotViews != maxViewStates || gotOrder != maxViewStates {
		t.Fatalf("views=%d order=%d, want %d", gotViews, gotOrder, maxViewStates)
	}

	if v := sMem.Window("w1").ViewState("f-0"); v != "" {
		t.Fatalf("oldest view state survived past cap: %q", v)
	}

	if v := sMem.Window("w1").ViewState(fmt.Sprintf("f-%d", maxViewStates+24)); v != fmt.Sprintf("v-%d", maxViewStates+24) {
		t.Fatalf("newest view state missing: %q", v)
	}

	// 2. RemoveWindow prunes views and dirty entries for that window only.
	sMem.Window("w2").SetViewState("keep", "kept")
	sMem.RemoveWindow("w1")

	sMem.mu.Lock()
	for k := range sMem.views {
		if k.Window == "w1" {
			t.Errorf("w1 view %+v left after RemoveWindow", k)
		}
	}

	for k := range sMem.dirty {
		if k.Window == "w1" {
			t.Errorf("w1 dirty %+v left after RemoveWindow", k)
		}
	}
	sMem.mu.Unlock()

	if v := sMem.Window("w2").ViewState("keep"); v != "kept" {
		t.Fatalf("w2 view lost after removing w1: %q", v)
	}

	// 3. Close stops debounce timer and flushes synchronously before DB close.
	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	s, err := OpenState(StateOptions{DB: db, Delay: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}

	s.Started()
	s.Window(win).UpdateUI(func(u *store.UIState) { u.BottomTab = "chart" })
	s.Window(win).SetViewState("file-close", "scroll-99")
	s.Close()
	// Second Close is idempotent.
	s.Close()

	// Closing the DB immediately after Close must not race any pending timer.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Further updates and Flush after Close must not write to the closed DB.
	s.Window(win).UpdateUI(func(u *store.UIState) { u.BottomTab = "plan" })
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush after Close returned %v", err)
	}

	// Wait past the original 5ms delay to verify no timer fires on closed DB.
	time.Sleep(25 * time.Millisecond)

	if _, lastErr := s.Writes(); lastErr != nil {
		t.Fatalf("unexpected write error after Close: %v", lastErr)
	}
}
