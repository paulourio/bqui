//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"maps"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"

	"github.com/paulourio/bqui/internal/app/picker"
)

// The preview lane is held until the next main-thread turn. A finished read
// cannot repaint until then, even with a fast source.
func TestPickerSelectionClearsPreviousPreview(t *testing.T) {
	var text, key string
	onMain(t, func() {
		previous := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "alpha"}, Title: "alpha"}
		next := picker.Hit{Key: picker.Key{Source: picker.Queries, Name: "beta"}, Title: "beta"}
		w := pickerWindow{
			rows: []picker.Hit{previous, next}, selected: previous, index: 0,
			preview: appkit.NewTextView(), action: appkit.Button("Open", func() {}),
			ctx: t.Context(), previewQueue: make(chan pickerPreview, 1),
		}
		w.preview.SetSpans([]appkit.Span{{Text: "alpha\nSELECT 1 AS alpha"}})
		w.selectRow(1)
		defer w.stopPreview()
		text = objc.GoString(objc.Msg(w.preview.View, "string"))
		key = w.selected.Key.Name
	})
	if key != "beta" {
		t.Fatalf("next row selection = %q", key)
	}
	if text != "" {
		t.Errorf("selected %q, preview %q", key, text)
	}
}

type pickerJobPageFixture struct{ app.JobsBackend }

func (pickerJobPageFixture) ListJobs(_ context.Context, _ bq.JobFilter) (*bq.JobPage, error) {
	return &bq.JobPage{Jobs: []*bigquery.JobListJobs{{
		JobReference:  &bigquery.JobReference{ProjectId: "synthetic-project", Location: "US", JobId: "synthetic-no-sql"},
		Configuration: &bigquery.JobConfiguration{JobType: "QUERY"},
		State:         "DONE",
	}}}, nil
}

func TestPickerInspectsJobWithoutSQL(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 'unchanged'")
	ref := bq.JobRef{Project: "synthetic-project", Location: "US", JobID: "synthetic-no-sql"}
	path := s.Workspace.Tab().File
	onMain(t, func() {
		s.opts.Jobs = pickerJobPageFixture{s.opts.Jobs}
		s.History.Model.Reload(ref.Project, false)
		s.openPicker()
		w := s.searchWin
		w.request.Sources = picker.Jobs
		w.request.Prompt = ref.JobID
		w.search()
	})
	await := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var done bool
			onMain(t, func() { done = check() })
			if done {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("picker native condition timed out")
	}
	await(func() bool {
		w := s.searchWin
		return w != nil && w.index >= 0 && w.index < len(w.rows) && w.rows[w.index].Key.Job() == ref
	})
	onMain(t, func() { s.searchWin.activate() })
	await(func() bool {
		j := s.Inspector.job
		return s.searchWin == nil && j != nil && j.ref == ref
	})
	if _, draft := s.Workspace.Draft(); draft || s.Workspace.Tab().File != path {
		t.Fatal("SQL-less job activation replaced the open document")
	}
}

func TestPickerPanelRectProportionalAndClamped(t *testing.T) {
	screen := appkit.MakeRect(0, 0, 1920, 1080)

	// Standard 1280x800 parent window scales proportionally and centers.
	r := pickerPanelRect(appkit.MakeRect(320, 140, 1280, 800), screen)
	if r.Size.Width != 1075 || r.Size.Height != 640 {
		t.Errorf("1280x800 size = %vx%v, want 1075x640", r.Size.Width, r.Size.Height)
	}
	if r.Origin.X != 423 || r.Origin.Y != 220 {
		t.Errorf("1280x800 origin = (%v, %v), want (423, 220)", r.Origin.X, r.Origin.Y)
	}

	// Large desktop parent caps at the maximum comfortable dimensions.
	big := pickerPanelRect(appkit.MakeRect(0, 0, 2560, 1440), appkit.MakeRect(0, 0, 2560, 1440))
	if big.Size.Width != pickerPanelMaxWidth || big.Size.Height != pickerPanelMaxHeight {
		t.Errorf("2560x1440 size = %vx%v, want %vx%v", big.Size.Width, big.Size.Height, pickerPanelMaxWidth, pickerPanelMaxHeight)
	}

	// Small parent uses the floor, clamped inside a small screen and shifted onscreen.
	small := pickerPanelRect(appkit.MakeRect(-100, 20, 700, 480), appkit.MakeRect(0, 0, 1000, 620))
	if small.Size.Width != 960 || small.Size.Height != 580 {
		t.Errorf("small parent size = %vx%v, want 960x580", small.Size.Width, small.Size.Height)
	}
	if small.Origin.X < 0 || small.Origin.Y < 0 || small.Origin.X+small.Size.Width > 1000 || small.Origin.Y+small.Size.Height > 620 {
		t.Errorf("small parent rect %+v extends outside screen", small)
	}

	// Missing screen falls back cleanly to proportional sizing.
	noScreen := pickerPanelRect(appkit.MakeRect(100, 100, 1400, 900), appkit.Rect{})
	if noScreen.Size.Width != 1176 || noScreen.Size.Height != 720 {
		t.Errorf("no-screen size = %vx%v, want 1176x720", noScreen.Size.Width, noScreen.Size.Height)
	}
}

func TestPickerSearchesLoadedExplorerTree(t *testing.T) {
	s := newReleaseShell(t)
	_ = openExplorerFixture(t, s)

	await := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var done bool
			onMain(t, func() { done = check() })
			if done {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("picker explorer search timed out")
	}

	onMain(t, func() { s.openPicker() })
	t.Cleanup(func() { onMain(t, func() { s.closePicker() }) })

	for _, query := range []string{"shakespeare", "tb:shakes", "ds:samples shakes"} {
		onMain(t, func() {
			w := s.searchWin
			w.request.Prompt = query
			w.search()
		})
		await(func() bool {
			w := s.searchWin
			if w == nil {
				return false
			}
			for _, row := range w.rows {
				if row.Key.Source == picker.Catalog && row.Object.Name == "shakespeare" {
					return true
				}
			}
			return false
		})
	}
}

func TestPickerPersistsSourceSelections(t *testing.T) {
	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	fileID := store.NewID()
	if _, err = lib.CreateNamedQueryID(wb.Name, "Current", fileID, "SELECT 'current_query_text'"); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const snapMarker = "synthetic_snapshot_only_marker"
	if _, err = db.AddSnapshot(t.Context(), fileID, "manual", "SELECT '"+snapMarker+"'", time.Now(), store.SnapshotLimits{Keep: 10, MaxBytes: 1 << 20}); err != nil {
		t.Fatal(err)
	}

	openShell := func() *Shell {
		t.Helper()

		st, serr := app.OpenState(app.StateOptions{DB: db, Delay: time.Hour})
		if serr != nil {
			t.Fatal(serr)
		}
		st.Started()
		t.Cleanup(st.Close)

		ws, werr := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
		if werr != nil {
			t.Fatal(werr)
		}

		fake := &app.FakeBackend{}

		var sh *Shell
		onMain(t, func() {
			var nerr error
			sh, nerr = NewShell(Options{
				Deterministic: true,
				Backend:       fake,
				Queries:       fake,
				Jobs:          fake,
				Workspace:     ws,
				State:         st,
				SpillDir:      t.TempDir(),
				Settings:      &store.Settings{BillingProject: "bqui-test"},
			})
			if nerr != nil {
				t.Fatal(nerr)
			}
		})
		t.Cleanup(func() { onMain(t, func() { sh.closePicker() }) })

		return sh
	}

	await := func(sh *Shell, check func(*pickerWindow) bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var done bool
			onMain(t, func() { done = sh.searchWin != nil && check(sh.searchWin) })
			if done {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		var note string
		var nRows int
		onMain(t, func() {
			if sh.searchWin != nil {
				note = objc.GoString(objc.Msg(sh.searchWin.note, "stringValue"))
				nRows = len(sh.searchWin.rows)
			}
		})
		t.Fatalf("picker condition timed out (note=%q rows=%d)", note, nRows)
	}

	s := openShell()

	// Fresh launch: Catalog, Queries and Jobs checked, Query Snapshot unchecked
	// by default, All scope active, and snapshot hits excluded.
	onMain(t, func() {
		s.openPicker()
		w := s.searchWin
		if w.request.Sources != picker.DefaultSources {
			t.Fatalf("initial sources = %b, want %b", w.request.Sources, picker.DefaultSources)
		}
		if !appkit.Checked(w.scopeButtons[0]) {
			t.Error("All scope radio should be checked by default")
		}
		if title := objc.GoString(objc.Msg(w.sourceChecks[picker.Snapshots], "title")); title != "Query Snapshot" {
			t.Errorf("snapshots checkbox title = %q, want %q", title, "Query Snapshot")
		}
		for _, item := range picker.SourceList {
			if got := appkit.Checked(w.sourceChecks[item.Bit]); got != item.DefaultEnabled {
				t.Errorf("source %s initial checked = %v, want %v", item.ID, got, item.DefaultEnabled)
			}
		}
		w.request.Prompt = snapMarker
		w.search()
	})
	await(s, func(w *pickerWindow) bool {
		return len(w.rows) == 0 && strings.HasPrefix(objc.GoString(objc.Msg(w.note, "stringValue")), "No matches")
	})

	// Check Query Snapshot and uncheck Jobs via real checkbox clicks.
	wantCustom := picker.Catalog | picker.Queries | picker.Snapshots
	wantOverrides := map[string]bool{"jobs": false, "snapshots": true}
	onMain(t, func() {
		w := s.searchWin
		objc.Msg(w.sourceChecks[picker.Snapshots], "performClick:", objc.Nil)
		objc.Msg(w.sourceChecks[picker.Jobs], "performClick:", objc.Nil)
		if w.request.Sources != wantCustom {
			t.Fatalf("after toggling checkboxes: %b, want %b", w.request.Sources, wantCustom)
		}
		if !appkit.Checked(w.sourceChecks[picker.Snapshots]) || appkit.Checked(w.sourceChecks[picker.Jobs]) {
			t.Error("checkbox states did not reflect clicks")
		}
		if !appkit.Checked(w.scopeButtons[0]) {
			t.Error("All scope radio should remain checked in All mode")
		}
		if got := s.savedState().PickerSources(); !maps.Equal(got, wantOverrides) {
			t.Fatalf("saved overrides = %v, want %v", got, wantOverrides)
		}

		// Temporary scope switches (⌘3, ⌘1) must not overwrite saved checkboxes,
		// and ⌘1 returns to the saved source selection.
		w.selectScope(2)
		if got := s.savedState().PickerSources(); !maps.Equal(got, wantOverrides) {
			t.Fatalf("saved overrides after ⌘3 = %v, want %v", got, wantOverrides)
		}
		w.selectScope(0)
		if w.request.Sources != wantCustom || !appkit.Checked(w.sourceChecks[picker.Snapshots]) || appkit.Checked(w.sourceChecks[picker.Jobs]) {
			t.Fatalf("⌘1 did not restore saved sources: %b", w.request.Sources)
		}

		// Re-invoking ⌘T while open also preserves saved checkboxes.
		s.openPicker()
		if w.request.Sources != wantCustom {
			t.Fatalf("re-invoking openPicker while open: sources=%b, want %b", w.request.Sources, wantCustom)
		}

		s.closePicker()
	})

	// Reopening Telescope in the same window restores the saved selection
	// and finds the snapshot hit while Query Snapshot is enabled.
	onMain(t, func() {
		s.openPicker()
		w := s.searchWin
		if w.request.Sources != wantCustom {
			t.Fatalf("reopened sources = %b, want %b", w.request.Sources, wantCustom)
		}
		if !appkit.Checked(w.sourceChecks[picker.Snapshots]) || appkit.Checked(w.sourceChecks[picker.Jobs]) {
			t.Error("reopened checkboxes did not restore saved state")
		}
		w.request.Prompt = snapMarker
		w.search()
	})
	await(s, func(w *pickerWindow) bool {
		for _, row := range w.rows {
			if row.Key.Source == picker.Snapshots {
				return true
			}
		}
		return false
	})

	// Flushing and relaunching in a fresh Shell keeps the saved selection.
	if err = s.State.Flush(); err != nil {
		t.Fatal(err)
	}
	onMain(t, func() { s.closePicker() })

	s2 := openShell()
	onMain(t, func() {
		s2.openPicker()
		w := s2.searchWin
		if w.request.Sources != wantCustom {
			t.Fatalf("relaunched sources = %b, want %b", w.request.Sources, wantCustom)
		}
		if !appkit.Checked(w.sourceChecks[picker.Snapshots]) || appkit.Checked(w.sourceChecks[picker.Jobs]) {
			t.Error("relaunched checkboxes did not restore saved state")
		}
		if !appkit.Checked(w.sourceChecks[picker.Catalog]) || !appkit.Checked(w.sourceChecks[picker.Queries]) {
			t.Error("Catalog and Queries should stay checked after relaunch")
		}

		// Toggling back to defaults clears saved overrides and hides snapshots again.
		objc.Msg(w.sourceChecks[picker.Snapshots], "performClick:", objc.Nil)
		objc.Msg(w.sourceChecks[picker.Jobs], "performClick:", objc.Nil)
		if w.request.Sources != picker.DefaultSources {
			t.Fatalf("after restoring defaults: sources=%b, want %b", w.request.Sources, picker.DefaultSources)
		}
		if got := s2.savedState().PickerSources(); len(got) != 0 {
			t.Fatalf("saved overrides after restoring defaults = %v, want empty", got)
		}
		w.request.Prompt = snapMarker
		w.search()
	})
	await(s2, func(w *pickerWindow) bool {
		return len(w.rows) == 0 && strings.HasPrefix(objc.GoString(objc.Msg(w.note, "stringValue")), "No matches")
	})
}

// Opening and closing the picker again and again retains no more theme
// colours.
func TestPickerReopenKeepsThemeColorsBounded(t *testing.T) {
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
			t.Errorf("expected s.themeColors unchanged across openPicker/closePicker cycles, got %d -> %d", before, after)
		}
	})
}
