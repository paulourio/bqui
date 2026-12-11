//go:build darwin

package ui

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

type countingBackend struct {
	*app.FakeBackend
	tableGets atomic.Int64
}

func (b *countingBackend) GetTable(ctx context.Context, ref bq.ObjectRef) (*bigquery.Table, error) {
	b.tableGets.Add(1)

	return b.FakeBackend.GetTable(ctx, ref)
}

func newInspectorWindowShell(t *testing.T, be app.Backend, fake *app.FakeBackend) *Shell {
	t.Helper()

	dir := t.TempDir()

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       be,
			Queries:       fake,
			Jobs:          fake,
			SpillDir:      dir,
			Settings:      &store.Settings{BillingProject: app.FakeProject},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Cleanup(func() {
		onMain(t, func() {
			s.closeInspectorWindows()
			s.closeResultsWindows()
		})
	})

	return s
}

func findMenuItem(items []appkit.MenuItem, title string) (appkit.MenuItem, bool) {
	for _, it := range items {
		if it.Title == title {
			return it, true
		}
	}

	return appkit.MenuItem{}, false
}

// TestInspectorWindowOpenCopyAndRelease checks opening a table inspector
// in a separate window, opening additional copies of the same table,
// independence from the docked inspector, and GC release after close.
func TestInspectorWindowOpenCopyAndRelease(t *testing.T) {
	fake := &app.FakeBackend{}
	be := &countingBackend{FakeBackend: fake}
	s := newInspectorWindowShell(t, be, fake)

	orders := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "orders"}
	customers := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "customers"}

	onMain(t, func() {
		if s.CommandEnabled("bqui.inspectorOpenWindow") {
			t.Error("bqui.inspectorOpenWindow enabled with empty inspector")
		}

		s.Inspector.Show(orders)
	})
	waitMain(t, "orders loaded in docked inspector", s.Inspector.TableLoaded)

	var w1, w2 *InspectorWindow

	onMain(t, func() {
		if !s.CommandEnabled("bqui.inspectorOpenWindow") {
			t.Error("bqui.inspectorOpenWindow disabled for loaded table")
		}

		if objc.Send[bool](s.Inspector.OpenWindowButton(), "isHidden") {
			t.Error("docked OpenWindowButton hidden for table")
		}

		s.Inspector.SelectSegment(segDetails)
		w1 = s.OpenInspectorWindow()
	})

	if w1 == nil {
		t.Fatal("OpenInspectorWindow returned nil")
	}

	onMain(t, func() {
		if got, want := w1.Title(), "Inspector — orders ("+app.FakeProject+".sales)"; got != want {
			t.Errorf("title = %q, want %q", got, want)
		}

		if w1.Inspector().Segment() != segDetails {
			t.Errorf("initial tab = %d, want Details (%d)", w1.Inspector().Segment(), segDetails)
		}

		if objc.Send[bool](w1.Inspector().MoreButton(), "isHidden") {
			t.Error("detached MoreButton is hidden")
		}

		appkit.CopyToPasteboard("-marker-")
		w1.Inspector().ClickCopy()

		if got := appkit.PasteboardString(); got != orders.FullID() {
			t.Errorf("Copy copied %q, want %q", got, orders.FullID())
		}

		// Opening the same table again opens a second copy window.
		w2 = w1.OpenCopy()
		if w2 == nil || w2 == w1 {
			t.Fatalf("OpenCopy returned %v (w1 %v), want distinct copy", w2, w1)
		}

		if n := len(s.InspectorWindows()); n != 2 {
			t.Errorf("InspectorWindows = %d, want 2", n)
		}

		// Moving the docked inspector to another table leaves w1 pinned.
		s.Inspector.Show(customers)
	})

	waitMain(t, "customers loaded in docked inspector", func() bool {
		return s.Inspector.Current().FullID() == customers.FullID() && s.Inspector.TableLoaded()
	})

	onMain(t, func() {
		if w1.Inspector().Current().FullID() != orders.FullID() {
			t.Errorf("w1 followed docked inspector to %q", w1.Inspector().Current().FullID())
		}
	})

	// Closing w1 frees it and its InspectorPane.
	wp, pp := weak.Make(w1), weak.Make(w1.Inspector())

	onMain(t, func() { objc.Msg(w1.Window, "performClose:", objc.Nil) })
	waitMain(t, "w1 closed", w1.Closed)

	onMain(t, func() {
		if n := len(s.InspectorWindows()); n != 1 {
			t.Errorf("InspectorWindows after close = %d, want 1", n)
		}
	})

	w1 = nil

	for deadline := time.Now().Add(5 * time.Second); wp.Value() != nil || pp.Value() != nil; {
		if time.Now().After(deadline) {
			t.Errorf("closed inspector window still reachable (window %v, pane %v)", wp.Value() != nil, pp.Value() != nil)

			break
		}

		runtime.GC()
		onMain(t, func() {})
		time.Sleep(50 * time.Millisecond)
	}
}

// TestInspectorWindowCap checks MaxInspectorWindows windows open, the
// next is refused, and closing one allows opening another.
func TestInspectorWindowCap(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newInspectorWindowShell(t, fake, fake)
	orders := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "orders"}

	var first *InspectorWindow

	onMain(t, func() {
		for i := range MaxInspectorWindows {
			w := s.OpenObjectInspectorWindow(orders)
			if w == nil {
				t.Fatalf("window %d refused under cap", i+1)
			}

			if i == 0 {
				first = w
			}
		}

		if extra := s.OpenObjectInspectorWindow(orders); extra != nil {
			t.Error("window opened past MaxInspectorWindows")
		}

		if n := len(s.InspectorWindows()); n != MaxInspectorWindows {
			t.Errorf("InspectorWindows = %d, want %d", n, MaxInspectorWindows)
		}

		objc.Msg(first.Window, "performClose:", objc.Nil)
	})

	waitMain(t, "first closed", first.Closed)

	onMain(t, func() {
		if w := s.OpenObjectInspectorWindow(orders); w == nil {
			t.Error("could not open window after closing one below cap")
		}
	})
}

// TestInspectorWindowActionsAndRefresh verifies the three-dots menu
// (Open in New Window, Add to Query, Insert Reference, Refresh) and that
// Refresh bypasses the cache to refetch metadata.
func TestInspectorWindowActionsAndRefresh(t *testing.T) {
	fake := &app.FakeBackend{}
	be := &countingBackend{FakeBackend: fake}
	s := newInspectorWindowShell(t, be, fake)

	orders := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "orders"}
	dataset := app.ObjectInfo{Kind: app.KindDataset, Project: app.FakeProject, Dataset: "sales"}

	var w, dw *InspectorWindow

	onMain(t, func() {
		w = s.OpenObjectInspectorWindow(orders)
		dw = s.OpenObjectInspectorWindow(dataset)
	})
	waitMain(t, "orders loaded in inspector window", w.Inspector().TableLoaded)

	beforeGets := be.tableGets.Load()

	onMain(t, func() {
		items := w.ActionMenu()
		for _, title := range []string{openWindowTitle, "Add to Query", "Query in New Query", "Insert Reference", "Refresh"} {
			it, ok := findMenuItem(items, title)
			if !ok {
				t.Fatalf("table action menu missing %q: %v", title, menuTitles(items))
			}

			if it.Symbol == "" {
				t.Errorf("action menu item %q has no SF Symbol", title)
			}
		}

		addItem, _ := findMenuItem(items, "Add to Query")
		addItem.Run()

		// Dataset menu has Open in New Window and Refresh, without Add to Query.
		dItems := dw.ActionMenu()
		if !hasItem(dItems, openWindowTitle) || !hasItem(dItems, "Refresh") {
			t.Errorf("dataset action menu = %v", menuTitles(dItems))
		}

		if hasItem(dItems, "Add to Query") {
			t.Errorf("dataset action menu unexpectedly offers Add to Query: %v", menuTitles(dItems))
		}

		refreshItem, _ := findMenuItem(items, "Refresh")
		refreshItem.Run()
	})

	waitMain(t, "Add to Query edited editor", func() bool {
		return strings.Contains(s.Workspace.Tab().SQL, "FROM "+orders.SQLName())
	})
	waitMain(t, "Refresh refetched table metadata", func() bool {
		return be.tableGets.Load() > beforeGets && w.Inspector().TableLoaded()
	})
}

// TestInspectorWindowJobAndRunAgain checks opening a job in a separate
// inspector window, its three-dots menu (Open in New Window, Run Again,
// Open Job, Refresh), and opening a copy of it.
func TestInspectorWindowJobAndRunAgain(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newInspectorWindowShell(t, fake, fake)

	r := runShown(t, s, "SELECT order_id FROM orders LIMIT 5")
	ref := *r.Snapshot().Job

	var w, copyWin *InspectorWindow

	onMain(t, func() {
		if !hasItem(s.History.jobMenu(app.JobRow{Ref: ref, SQL: "SELECT 1"}), "Inspect in New Window") {
			t.Error("History job menu lacks Inspect in New Window")
		}

		w = s.OpenJobInspectorWindow(ref)
	})

	if w == nil {
		t.Fatal("OpenJobInspectorWindow returned nil")
	}

	waitMain(t, "job loaded in inspector window", w.Inspector().JobLoaded)

	onMain(t, func() {
		if !strings.HasPrefix(w.Title(), "Inspector — "+ref.JobID) {
			t.Errorf("job window title = %q", w.Title())
		}

		items := w.ActionMenu()
		for _, title := range []string{openWindowTitle, runAgainTitle, openJobTitle, "Refresh"} {
			it, ok := findMenuItem(items, title)
			if !ok {
				t.Fatalf("job action menu missing %q: %v", title, menuTitles(items))
			}

			if it.Symbol == "" {
				t.Errorf("job action menu item %q has no SF Symbol", title)
			}

			if it.Disabled {
				t.Errorf("job action menu item %q unexpectedly disabled (%s)", title, it.ToolTip)
			}
		}

		copyWin = w.OpenCopy()
		if copyWin == nil || copyWin == w {
			t.Fatal("job OpenCopy did not open a second window")
		}
	})

	waitMain(t, "job copy loaded", copyWin.Inspector().JobLoaded)
}

// TestInspectorWindowPreviewDrawerAndKeys checks Preview loading, opening
// the window's local row drawer without touching the main inspector, key
// routing (zoom, tabs, blocking editor Run), and context menu entries.
func TestInspectorWindowPreviewDrawerAndKeys(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newInspectorWindowShell(t, fake, fake)

	orders := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "sales", Name: "orders"}

	var w *InspectorWindow

	onMain(t, func() {
		// Explorer object menu offers Open in New Window for tables, views,
		// datasets, routines and models, and not for projects.
		for _, info := range []app.ObjectInfo{
			orders,
			{Kind: app.KindView, Project: app.FakeProject, Dataset: "sales", Name: "v"},
			{Kind: app.KindDataset, Project: app.FakeProject, Dataset: "sales"},
			{Kind: app.KindRoutine, Project: app.FakeProject, Dataset: "sales", Name: "fn"},
			{Kind: app.KindModel, Project: app.FakeProject, Dataset: "sales", Name: "m"},
		} {
			if !slices.Contains(s.ObjectMenuTitles(info), openWindowTitle) {
				t.Errorf("objectMenu(%s) lacks %q", info.Kind, openWindowTitle)
			}
		}

		proj := app.ObjectInfo{Kind: app.KindProject, Project: app.FakeProject}
		if slices.Contains(s.ObjectMenuTitles(proj), openWindowTitle) {
			t.Error("objectMenu(project) unexpectedly offers Open in New Window")
		}

		w = s.OpenObjectInspectorWindow(orders)
	})

	waitMain(t, "orders loaded", w.Inspector().TableLoaded)

	onMain(t, func() {
		w.Inspector().SelectSegment(segPreview)
	})

	waitMain(t, "preview rows loaded in inspector window", func() bool {
		r := w.Inspector().PreviewPane().Current()
		if r == nil {
			return false
		}

		snap := r.Snapshot()
		if snap.State != app.RunDone || snap.Grid == nil {
			return false
		}

		rows, _, _ := snap.Grid.Size()

		return rows > 0
	})

	onMain(t, func() {
		// Trigger Preview row inspection -> opens local row drawer, leaving main inspector empty.
		fields := []results.Field{{Name: "order_id", Type: "INT64"}}
		w.Inspector().PreviewPane().Inspect(fields, []any{"1042"}, 0, "order_id")

		if !w.DrawerOpen() {
			t.Error("row drawer did not open on Preview row inspect")
		}

		if got := w.DrawerTitle(); got != "Row 1" {
			t.Errorf("DrawerTitle = %q, want Row 1", got)
		}

		if s.Inspector.Current().Name != "" {
			t.Errorf("main inspector changed to %q", s.Inspector.Current().Name)
		}

		// Keys: ⌘= zooms preview locally; ⌃⇧2 switches tab locally; ⌘↩ is blocked.
		mainZoom := s.zoom.Level(app.ZoomPreview)
		if !w.HandleKey(appkit.KeyEvent{Chars: "=", Flags: appkit.ModCommand}) || w.ZoomLevel() != mainZoom+1 {
			t.Errorf("⌘= in inspector window: zoom %d, want %d", w.ZoomLevel(), mainZoom+1)
		}

		if s.zoom.Level(app.ZoomPreview) != mainZoom {
			t.Error("⌘= in inspector window zoomed main window")
		}

		// AppKit reports ⌃⇧2 as "@" on a US layout, "2" without Shift.
		if !w.HandleKey(appkit.KeyEvent{Chars: "@", Unshifted: "2", Flags: appkit.ModControl | appkit.ModShift}) || w.Inspector().Segment() != segDetails {
			t.Errorf("⌃⇧2 in inspector window: seg %d, want Details (%d)", w.Inspector().Segment(), segDetails)
		}

		if !w.HandleKey(appkit.KeyEvent{Chars: "\r", Flags: appkit.ModCommand}) {
			t.Error("⌘↩ in inspector window was not consumed")
		}
	})
}
