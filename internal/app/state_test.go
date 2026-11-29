package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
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
	if s.Mode() != RestoreAll || s.Launch().Sidebar != "" {
		t.Fatalf("first launch: mode %v, layout %+v", s.Mode(), s.Launch())
	}

	s.Started()
	s.UpdateUI(func(u *store.UIState) { *u = fullLayout() })
	s.SetViewState("file-1", `{"scrollTop":120}`)
	s.SetViewState("", "ignored")

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	s2 := mustOpenState(t, db, false)
	got := s2.Launch()

	if s2.Mode() != RestoreAll || got.Sidebar != "workbooks" || got.Results == nil || len(got.Expanded) != 2 || got.Inspected == nil {
		t.Fatalf("relaunch: mode %v, layout %+v", s2.Mode(), got)
	}

	if v := s2.ViewState("file-1"); v != `{"scrollTop":120}` {
		t.Fatalf("view state = %q", v)
	}
}

func TestStateSkipsUnchangedWrites(t *testing.T) {
	db := openStateDB(t)
	s := mustOpenState(t, db, false)

	s.UpdateUI(func(u *store.UIState) { u.BottomTab = "json" })
	_ = s.Flush()
	s.UpdateUI(func(u *store.UIState) { u.BottomTab = "json" }) // same value
	s.SetViewState("f", "a")
	s.SetViewState("f", "a") // same value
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
	s.UpdateUI(func(u *store.UIState) { *u = fullLayout() })
	s.SetViewState("f", "v")
	_ = s.Flush()

	// This launch crashes before Started.
	mustOpenState(t, db, false)

	s3 := mustOpenState(t, db, false)
	got := s3.Launch()

	if s3.Mode() != RestoreSafe {
		t.Fatalf("mode = %v, want RestoreSafe", s3.Mode())
	}

	if got.Results != nil || got.Inspected != nil || got.Expanded != nil || got.Sidebar != "workbooks" || got.BottomTab != "plan" {
		t.Fatalf("safe layout = %+v; want panes kept, data-loading parts dropped", got)
	}

	if v := s3.ViewState("f"); v != "" {
		t.Errorf("safe mode restored a view state: %q", v)
	}

	// The saved layout is kept for when the launch succeeds.
	if u := s3.UI(); u.Results == nil {
		t.Error("safe mode forgot the saved results")
	}

	s3.Started()

	if s4 := mustOpenState(t, db, false); s4.Mode() != RestoreAll || s4.Launch().Results == nil {
		t.Errorf("after a good launch: mode %v, layout %+v", s4.Mode(), s4.Launch())
	}
}

func TestStateSkipAndReset(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	s.Started()
	s.UpdateUI(func(u *store.UIState) { *u = fullLayout() })
	s.SetViewState("f", "v")
	_ = s.Flush()

	skipped := mustOpenState(t, db, true)
	if skipped.Mode() != RestoreNone || skipped.Launch().Sidebar != "" || skipped.UI().Sidebar != "" || skipped.ViewState("f") != "" {
		t.Fatalf("skip: mode %v, launch %+v, ui %+v", skipped.Mode(), skipped.Launch(), skipped.UI())
	}

	skipped.Started()

	s2 := mustOpenState(t, db, false)
	if err := s2.Reset(); err != nil {
		t.Fatal(err)
	}

	if s2.UI().Sidebar != "" || s2.ViewState("f") != "" {
		t.Fatalf("reset kept state: %+v", s2.UI())
	}

	if s3 := mustOpenState(t, db, false); s3.Launch().Sidebar != "" || s3.ViewState("f") != "" {
		t.Fatalf("reset did not reach the database: %+v", s3.Launch())
	}
}

// Resetting the interface returns the layout to its defaults but keeps the
// inspected object, the results and the open query's view state.
func TestStateResetInterfaceKeepsWhatIsShown(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	s.Started()

	full := fullLayout()
	full.InspectorTab = "preview"
	Zoom{Editor: 2, Results: -1}.Save(&full)
	s.UpdateUI(func(u *store.UIState) { *u = full })
	s.SetViewState("open", "cursor-open")
	s.SetViewState("other", "cursor-other")
	_ = s.Flush()

	s2 := mustOpenState(t, db, false)
	s2.Started()

	if err := s2.ResetInterface("open"); err != nil {
		t.Fatal(err)
	}

	_ = s2.Flush()

	for name, st := range map[string]*State{"in memory": s2, "relaunched": mustOpenState(t, db, false)} {
		u := st.UI()
		if name == "relaunched" {
			u = st.Launch()
		}

		if u.Sidebar != "" || u.BottomTab != "" || len(u.Expanded) != 0 || u.EditorZoom != 0 || u.ResultsZoom != 0 {
			t.Errorf("%s: layout not reset: %+v", name, u)
		}

		if u.Inspected == nil || *u.Inspected != *full.Inspected || u.InspectorTab != "preview" {
			t.Errorf("%s: inspector not kept: %+v / %q", name, u.Inspected, u.InspectorTab)
		}

		if u.Results == nil || *u.Results != *full.Results {
			t.Errorf("%s: results not kept: %+v", name, u.Results)
		}

		if st.ViewState("open") != "cursor-open" || st.ViewState("other") != "" {
			t.Errorf("%s: view states open %q, other %q", name, st.ViewState("open"), st.ViewState("other"))
		}
	}

	// No open query: every view state goes.
	if err := s2.ResetInterface(""); err != nil || s2.ViewState("open") != "" {
		t.Errorf("no open query: err %v, open view %q", err, s2.ViewState("open"))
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

	s.UpdateUI(func(u *store.UIState) { u.Sidebar = "workbooks" })
	s.SetViewState("f", "v")

	if err := s.Flush(); err != nil || s.UI().Sidebar != "workbooks" || s.ViewState("f") != "v" {
		t.Fatalf("in-memory state: %+v %v", s.UI(), err)
	}

	s.Started()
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
	if r, ok := ResultsRefOf(RunSnapshot{Kind: "query", State: RunDone, Job: job}); !ok || r.JobID != "j1" || r.Location != "EU" {
		t.Errorf("query ref = %+v %v", r, ok)
	}

	if _, ok := ResultsRefOf(RunSnapshot{Kind: "query", State: RunFailed, Job: job}); ok {
		t.Error("failed runs are not reopened")
	}

	table := &bq.TableRef{Project: "p", Dataset: "d", Table: "t"}
	if r, ok := ResultsRefOf(RunSnapshot{Kind: "preview", State: RunDone, ResultTable: table}); !ok || r.JobID != "" || r.Table != "t" {
		t.Errorf("preview ref = %+v %v", r, ok)
	}
}
