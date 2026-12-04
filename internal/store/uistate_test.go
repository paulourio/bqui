package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// migrationIndex is the schema version just before the migration whose
// statement starts with prefix.
func migrationIndex(t *testing.T, prefix string) int {
	t.Helper()

	i := slices.IndexFunc(schema, func(q string) bool { return strings.HasPrefix(q, prefix) })
	if i < 0 {
		t.Fatalf("no migration starts with %q", prefix)
	}

	return i
}

func testWindow(id string) WindowLayout {
	return WindowLayout{
		ID: id, Tab: id, Library: "/libs/" + id,
		Frame:  "120 80 1280 800 0 0 1728 1080",
		Splits: &Splits{Sidebar: 240, Inspector: 440, Editor: 412, InspectorCollapsed: true},
		UI: UIState{
			Sidebar: "workbooks", BottomTab: "json", InspectorTab: "preview",
			SchemaColumns: []string{"type", "name", "attr", "description"},
			Inspected:     &ObjectKey{Kind: "table", Project: "p", Dataset: "d", Name: "t"},
			Expanded:      []string{"p", "p.d"}, CollapsedWorkbooks: []string{"old"},
			CollapsedTableGroups: []string{"reference"},
			Results:              &ResultsRef{Project: "p", Location: "US", JobID: "job_1"},
			EditorZoom:           2, ResultsZoom: -3, PreviewZoom: 5,
			LineageLayout: "top-to-bottom",
		},
	}
}

func TestLayoutRoundTripAndReset(t *testing.T) {
	ctx := context.Background()
	db, path := openTest(t)

	if got, v1, err := db.LoadLayout(ctx); err != nil || v1 || len(got.Windows) != 0 {
		t.Fatalf("fresh layout = %+v, v1 %v, %v", got, v1, err)
	}

	want := Layout{Version: LayoutVersion, Key: "w2", Windows: []WindowLayout{testWindow("w2"), testWindow(FirstWindow)}}

	enc, err := EncodeLayout(want)
	if err != nil {
		t.Fatal(err)
	}

	if again, _ := EncodeLayout(want); string(again) != string(enc) {
		t.Fatal("encoding is not canonical")
	}

	if err = db.SaveLayout(ctx, enc); err != nil {
		t.Fatal(err)
	}

	if err = db.SaveViewStates(ctx, map[ViewKey]string{{"w2", "f1"}: `{"a":1}`}, 10); err != nil {
		t.Fatal(err)
	}

	_ = db.Close()

	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	got, v1, err := db2.LoadLayout(ctx)
	if err != nil || v1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("restored = %+v, v1 %v, %v\nwant %+v", got, v1, err, want)
	}

	if v, _ := db2.ViewState(ctx, ViewKey{"w2", "f1"}); v != `{"a":1}` {
		t.Fatalf("view state = %q", v)
	}

	if err := db2.SaveChartPicks(ctx, "f1", []byte("{}"), testAt); err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"f1", ColumnStylesTableKey("p", "d", "t")} {
		if err := db2.SaveColumnStyles(ctx, k, []byte(`{"v":1}`), testAt); err != nil {
			t.Fatal(err)
		}
	}

	if err := db2.ResetUIState(ctx); err != nil {
		t.Fatal(err)
	}

	// A query's picks and styles belong to the query; a preview's go.
	if _, ok, err := db2.LoadChartPicks(ctx, "f1"); !ok || err != nil {
		t.Errorf("chart picks after reset: %v, %v", ok, err)
	}

	if b, _ := db2.ColumnStyles(ctx, "f1"); b == nil {
		t.Error("a query's column styles were reset")
	}

	if b, _ := db2.ColumnStyles(ctx, ColumnStylesTableKey("p", "d", "t")); b != nil {
		t.Error("a preview's column styles were kept")
	}

	if got, _, _ := db2.LoadLayout(ctx); len(got.Windows) != 0 {
		t.Errorf("after reset = %+v", got)
	}

	if v, _ := db2.ViewState(ctx, ViewKey{"w2", "f1"}); v != "" {
		t.Errorf("view state after reset = %q", v)
	}
}

// The lineage direction is saved only when it is not the default.
func TestLineageLayoutOmitted(t *testing.T) {
	w := testWindow("w")
	w.UI.LineageLayout = ""

	enc, err := EncodeLayout(Layout{Version: LayoutVersion, Key: "w", Windows: []WindowLayout{w}})
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(enc), "lineageLayout") {
		t.Errorf("an empty direction is saved: %s", enc)
	}
}

// TestLayoutReadsVersion1 reads the bare UIState bqui saved before layout
// version 2 as one window, and flags it so the frame and splits are read
// from AppKit's autosave once. A version 2 row (the control) is not
// flagged.
func TestLayoutReadsVersion1(t *testing.T) {
	l, v1, err := DecodeLayout([]byte(`{"sidebar":"workbooks","bottomTab":"json","editorZoom":2}`))
	if err != nil || !v1 {
		t.Fatalf("v1 row: v1 %v, %v", v1, err)
	}

	w, ok := l.Window(FirstWindow)
	if !ok || len(l.Windows) != 1 || l.Key != FirstWindow || w.Tab != FirstWindow ||
		w.UI.Sidebar != "workbooks" || w.UI.BottomTab != "json" || w.UI.EditorZoom != 2 || w.Frame != "" || w.Splits != nil {
		t.Fatalf("v1 row became %+v", l)
	}

	enc, _ := EncodeLayout(l)
	if _, again, err := DecodeLayout(enc); err != nil || again {
		t.Errorf("control: a version 2 row reads as v1 = %v, %v", again, err)
	}
}

// TestLayoutKeepsAtMostMaxWindows crosses the window bound; a layout at
// the bound (the control) keeps every window.
func TestLayoutKeepsAtMostMaxWindows(t *testing.T) {
	for _, n := range []int{MaxLayoutWindows, MaxLayoutWindows + 2} {
		l := Layout{Version: LayoutVersion}
		for i := range n {
			l.Windows = append(l.Windows, WindowLayout{ID: fmt.Sprint("w", i)})
		}

		enc, _ := EncodeLayout(l)

		got, _, err := DecodeLayout(enc)
		if err != nil || len(got.Windows) != min(n, MaxLayoutWindows) || got.Windows[0].ID != "w0" {
			t.Errorf("%d windows decoded to %d, %v", n, len(got.Windows), err)
		}
	}
}

func TestViewStatesKeepTheNewest(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	for i := range 5 {
		if err := db.SaveViewStates(ctx, map[ViewKey]string{{FirstWindow, fmt.Sprint("f", i)}: "s"}, 3); err != nil {
			t.Fatal(err)
		}
	}

	var n int
	if err := db.db.QueryRowContext(ctx, `SELECT count(*) FROM view_states`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("rows = %d, %v", n, err)
	}

	if v, _ := db.ViewState(ctx, ViewKey{FirstWindow, "f4"}); v != "s" {
		t.Error("the newest state was pruned")
	}
}

// TestViewStatePrefersTheWindow returns a window's own state of a file,
// and for a window without one, the newest any window saved.
func TestViewStatePrefersTheWindow(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	for _, k := range []ViewKey{{"a", "f"}, {"b", "f"}} {
		if err := db.SaveViewStates(ctx, map[ViewKey]string{k: "from " + k.Window}, 10); err != nil {
			t.Fatal(err)
		}
	}

	for win, want := range map[string]string{"a": "from a", "b": "from b", "c": "from b"} {
		if v, _ := db.ViewState(ctx, ViewKey{win, "f"}); v != want {
			t.Errorf("window %s: view state %q, want %q", win, v, want)
		}
	}
}

// TestViewStatesMigrateToTheFirstWindow opens a database made before view
// states had a window: its rows become the first window's.
func TestViewStatesMigrateToTheFirstWindow(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "bqui.db")

	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}

	before := migrationIndex(t, "CREATE TABLE view_states_by_window")

	for _, q := range schema[:before] {
		if _, err = raw.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	if _, err = raw.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, before)); err != nil {
		t.Fatal(err)
	}

	if _, err = raw.ExecContext(ctx, `INSERT INTO view_states (file_id, state, updated) VALUES ('f', 'old', 1)`); err != nil {
		t.Fatal(err)
	}

	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if v, _ := db.ViewState(ctx, ViewKey{FirstWindow, "f"}); v != "old" {
		t.Errorf("migrated view state = %q, want old", v)
	}

	var win string
	if err := db.db.QueryRowContext(ctx, `SELECT window_id FROM view_states WHERE file_id = 'f'`).Scan(&win); err != nil || win != FirstWindow {
		t.Errorf("migrated row window = %q, %v", win, err)
	}
}

func TestMarkLaunchAndSaveCursor(t *testing.T) {
	ctx := context.Background()
	db, _ := openTest(t)

	if prev, err := db.MarkLaunch(ctx, LaunchStarting); err != nil || prev != "" {
		t.Fatalf("first launch prev = %q, %v", prev, err)
	}

	if prev, _ := db.MarkLaunch(ctx, LaunchStarted); prev != LaunchStarting {
		t.Fatalf("prev = %q", prev)
	}

	if found, err := db.SaveCursor(ctx, "main", 1, 2); err != nil || found {
		t.Fatalf("cursor on a missing tab = %v, %v", found, err)
	}

	if err := db.SaveTab(ctx, Tab{ID: "main", Title: "T", SQL: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}

	if found, err := db.SaveCursor(ctx, "main", 4, 5); err != nil || !found {
		t.Fatalf("cursor = %v, %v", found, err)
	}

	tabs, _ := db.Tabs(ctx)
	if len(tabs) != 1 || tabs[0].CursorLine != 4 || tabs[0].CursorCol != 5 || tabs[0].SQL != "SELECT 1" {
		t.Fatalf("tabs = %+v", tabs)
	}
}

// TestLayoutDropsJobHistoryFold reads a version 1 row saved while the
// Workbooks tree had a Job History section: it decodes, and its key is
// gone once the layout is encoded again.
func TestLayoutDropsJobHistoryFold(t *testing.T) {
	l, v1, err := DecodeLayout([]byte(`{"sidebar":"workbooks","collapsedWorkbooks":["w"],"jobHistoryCollapsed":true}`))
	if err != nil || !v1 {
		t.Fatalf("old row: v1 %v, %v", v1, err)
	}

	w, ok := l.Window(FirstWindow)
	if !ok || w.UI.Sidebar != "workbooks" || fmt.Sprint(w.UI.CollapsedWorkbooks) != "[w]" {
		t.Fatalf("old row = %+v", l)
	}

	enc, err := EncodeLayout(l)
	if err != nil || strings.Contains(string(enc), "jobHistory") || !strings.Contains(string(enc), `"collapsedWorkbooks"`) {
		t.Fatalf("re-encoded = %s, %v", enc, err)
	}
}
