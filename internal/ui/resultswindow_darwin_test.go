//go:build darwin

package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// newCopyShell builds a Shell over the fake backend with its spill files
// in the returned folder.
func newCopyShell(t *testing.T) (*Shell, string) {
	t.Helper()

	fake := &app.FakeBackend{}

	return newCopyShellOver(t, fake, fake)
}

// newCopyShellOver is newCopyShell with queries run by queries.
func newCopyShellOver(t *testing.T, fake *app.FakeBackend, queries app.QueryBackend) (*Shell, string) {
	t.Helper()

	dir := t.TempDir()

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: queries, Jobs: fake, SpillDir: dir,
			Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Cleanup(func() {
		onMain(t, func() { s.closeResultsWindows() })
	})

	return s, dir
}

func spillsIn(t *testing.T, dir string) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "bqui-result-*.spill"))
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// runShown runs sql in s and waits for it to finish.
func runShown(t *testing.T, s *Shell, sql string) *app.Run {
	t.Helper()

	var r *app.Run

	onMain(t, func() {
		s.RunSQL(sql)
		r = s.Results.Current()
	})

	if r == nil {
		t.Fatalf("RunSQL(%q) started no run", sql)
	}

	waitDone(t, r)

	return r
}

func openCopy(t *testing.T, s *Shell, tab int) *ResultsWindow {
	t.Helper()

	var w *ResultsWindow

	onMain(t, func() { w = s.OpenResultsWindow(tab) })

	return w
}

// TestResultsWindowKeepsRunAfterMainRuns checks a copy keeps its run past
// the main window's next run, loads more of it, and frees it on close.
func TestResultsWindowKeepsRunAfterMainRuns(t *testing.T) {
	s, dir := newCopyShell(t)

	a := runShown(t, s, "SELECT order_id, customer FROM orders LIMIT 30000")
	waitMain(t, "A's first window", func() bool { snap := a.Snapshot(); return snap.More && !snap.LoadingMore })

	aSpills := spillsIn(t, dir)
	if len(aSpills) != 1 {
		t.Fatalf("spill files after A = %v", aSpills)
	}

	w := openCopy(t, s, TabResults)
	if w == nil {
		t.Fatal("no results window")
	}

	if n := a.Owners(); n != 2 {
		t.Errorf("owners after opening = %d, want 2", n)
	}

	runShown(t, s, "SELECT customer FROM orders LIMIT 20")

	onMain(t, func() {
		if w.Run() != a || w.Results().Current() != a {
			t.Error("the copy does not show A any more")
		}
	})

	if files := spillsIn(t, dir); !slices.Contains(files, aSpills[0]) {
		t.Fatalf("A's spill file went with the main window's next run: %v", files)
	}

	rel, err := a.Hold()
	if err != nil {
		t.Fatalf("Hold on A after B: %v", err)
	}

	rel()

	var before int64

	onMain(t, func() {
		before, _, _ = a.Snapshot().Grid.Size()
		w.Results().requestMore()
	})

	waitMain(t, "more rows in the copy", func() bool {
		rows, _, _ := a.Snapshot().Grid.Size()

		return rows > before
	})

	wp, rp := weak.Make(w), weak.Make(w.Results())

	onMain(t, func() { objc.Msg(w.Window, "performClose:", objc.Nil) })
	waitMain(t, "the copy closed", w.Closed)

	waitMain(t, "A's spill file removed", func() bool { return !slices.Contains(spillsIn(t, dir), aSpills[0]) })

	if _, err := a.Hold(); !errors.Is(err, app.ErrResultsClosed) {
		t.Errorf("Hold after the copy closed = %v, want ErrResultsClosed", err)
	}

	w = nil

	for deadline := time.Now().Add(5 * time.Second); wp.Value() != nil || rp.Value() != nil; {
		if time.Now().After(deadline) {
			t.Errorf("closed results window still reachable (window %v, pane %v)", wp.Value() != nil, rp.Value() != nil)

			break
		}

		runtime.GC()
		onMain(t, func() {})
		time.Sleep(50 * time.Millisecond)
	}
}

// TestResultsWindowCap checks MaxResultsWindows copies open and the next
// is refused.
func TestResultsWindowCap(t *testing.T) {
	s, _ := newCopyShell(t)

	for i := range MaxResultsWindows {
		runShown(t, s, fmt.Sprintf("SELECT order_id FROM orders LIMIT %d", 10+i))

		if w := openCopy(t, s, TabResults); w == nil {
			t.Fatalf("copy %d refused under the cap", i+1)
		}
	}

	runShown(t, s, "SELECT order_id FROM orders LIMIT 99")

	if w := openCopy(t, s, TabResults); w != nil {
		t.Error("a copy opened over the cap")
	}

	if n := len(s.ResultsWindows()); n != MaxResultsWindows {
		t.Errorf("%d results windows, want %d", n, MaxResultsWindows)
	}
}

// TestResultsWindowOnePerRun checks a second open of one run brings its
// window back, and another run opens a new one.
func TestResultsWindowOnePerRun(t *testing.T) {
	s, _ := newCopyShell(t)

	a := runShown(t, s, "SELECT order_id FROM orders LIMIT 7")
	w := openCopy(t, s, TabResults)
	again := openCopy(t, s, TabJSON)

	onMain(t, func() {
		if again != w || len(s.ResultsWindows()) != 1 {
			t.Errorf("second open: same window %v, windows %d", again == w, len(s.ResultsWindows()))
		}

		if w.Selected() != TabJSON {
			t.Errorf("selected tab %d, want JSON", w.Selected())
		}
	})

	if n := a.Owners(); n != 2 {
		t.Errorf("owners = %d, want 2", n)
	}

	runShown(t, s, "SELECT order_id FROM orders LIMIT 8")

	if other := openCopy(t, s, TabResults); other == nil || other == w || len(s.ResultsWindows()) != 2 {
		t.Error("another run did not open a window of its own")
	}
}

func hasItem(items []appkit.MenuItem, title string) bool {
	return slices.ContainsFunc(items, func(it appkit.MenuItem) bool { return it.Title == title })
}

// TestResultsWindowMenuItems checks the Results and JSON menus offer
// Open in New Window, and the preview and the copy's own panes do not.
func TestResultsWindowMenuItems(t *testing.T) {
	s, _ := newCopyShell(t)

	runShown(t, s, "SELECT order_id FROM orders LIMIT 7")
	onMain(t, func() { s.JSON.Update(s.Results.snap) })

	onMain(t, func() {
		if !hasItem(s.Results.MenuItems(0, ""), openWindowTitle) {
			t.Error("the Results menu lacks Open in New Window")
		}

		if !hasItem(s.JSON.MenuItems(0), openWindowTitle) || !hasItem(s.JSON.MenuItems(-1), openWindowTitle) {
			t.Error("the JSON menu lacks Open in New Window")
		}

		if s.Inspector.PreviewPane().OpenWindow != nil {
			t.Error("the preview offers Open in New Window")
		}
	})

	w := openCopy(t, s, TabResults)

	onMain(t, func() {
		if hasItem(w.Results().MenuItems(0, ""), openWindowTitle) || hasItem(w.JSON().MenuItems(0), openWindowTitle) {
			t.Error("a copy offers a copy of itself")
		}

		if !hasItem(w.Results().MenuItems(0, ""), "Copy Rows") {
			t.Error("the copy's Results menu is empty (control)")
		}
	})
}

// TestResultsWindowKeys checks the copy's keys: zoom acts on it alone,
// and Run is consumed without reaching the editor window.
func TestResultsWindowKeys(t *testing.T) {
	s, _ := newCopyShell(t)

	a := runShown(t, s, "SELECT order_id FROM orders LIMIT 7")
	w := openCopy(t, s, TabResults)

	onMain(t, func() {
		main := s.zoom.Level(app.ZoomResults)

		if !w.HandleKey(appkit.KeyEvent{Chars: "=", Flags: appkit.ModCommand}) || w.ZoomLevel() != main+1 {
			t.Errorf("⌘= in the copy: zoom %d, want %d", w.ZoomLevel(), main+1)
		}

		if s.zoom.Level(app.ZoomResults) != main {
			t.Error("⌘= in the copy zoomed the main window")
		}

		if !w.HandleKey(appkit.KeyEvent{Chars: "\r", Flags: appkit.ModCommand}) {
			t.Error("⌘↩ in the copy was not consumed")
		}

		if s.Results.Current() != a {
			t.Error("⌘↩ in the copy started a run in the main window")
		}
	})
}

// TestResultsWindowDrawer checks a double-click in the copy opens its
// drawer and leaves the main window's inspector alone.
func TestResultsWindowDrawer(t *testing.T) {
	s, _ := newCopyShell(t)

	runShown(t, s, "SELECT order_id FROM orders LIMIT 7")
	w := openCopy(t, s, TabResults)

	onMain(t, func() {
		s.Inspector.ShowSections("marker", "", nil)

		if w.DrawerOpen() {
			t.Error("the drawer is open before any row (control)")
		}

		w.Results().InspectCell(0, 0)

		if !w.DrawerOpen() || w.DrawerTitle() != "Row 1" {
			t.Errorf("drawer open %v, title %q", w.DrawerOpen(), w.DrawerTitle())
		}

		if got := s.Inspector.Current().Name; got != "marker" {
			t.Errorf("the main inspector shows %q", got)
		}
	})
}

// TestResultsWindowJobInfo checks the copy's Job info tab loads the job
// when first chosen, and not before.
func TestResultsWindowJobInfo(t *testing.T) {
	s, _ := newCopyShell(t)

	runShown(t, s, "SELECT order_id FROM orders LIMIT 7")
	w := openCopy(t, s, TabResults)

	onMain(t, func() {
		if w.jobShown != "" {
			t.Errorf("job info loaded at open: %q", w.jobShown)
		}

		w.SelectTab(TabJob)
	})

	waitMain(t, "the copy's job info", func() bool { return w.panes.Job.Rows() > 0 })
}

// menuValidation maps each command item of items to whether it has its
// own validation (an Enabled func, hence a command target).
func menuValidation(items []appkit.MenuItem, out map[string]bool) {
	for _, it := range items {
		if it.Submenu != nil {
			menuValidation(it.Submenu.Items, out)
		}

		if it.ID != "" {
			out[it.ID] = it.Enabled != nil
		}
	}
}

// TestResultsWindowRoutingAddsNoTargets checks the menu items keep their
// kind of target: routing for results windows wraps no item that did not
// validate already, so a main menu holds as many command targets as
// before (the windows-cycles slack counts them).
func TestResultsWindowRoutingAddsNoTargets(t *testing.T) {
	s, _ := newCopyShell(t)

	onMain(t, func() {
		before := map[string]bool{}
		for _, m := range s.menus() {
			menuValidation(m.Items, before)
		}

		s.boundMenus()

		for id, validated := range before {
			it, _ := s.commandItem(id)
			if got := it.Enabled != nil; got != validated {
				t.Errorf("%s: validates %v after binding, %v before", id, got, validated)
			}
		}

		if !s.CommandEnabled("bqui.newQuery") {
			t.Error("New Query disabled with no results window key (control)")
		}

		// A RoleResults item is routed by wrapping its Enabled: one
		// without it would act on the editor window.
		for id, validated := range before {
			if app.ResultsWindowRole(id) == app.RoleResults && !validated {
				t.Errorf("%s acts on a results window but does not validate", id)
			}
		}
	})
}

// pageGate serves the first page of a query's rows and then holds every
// later page until the run's context ends (hold), or fails it (fail): a
// run that has a grid while it is still fetching, cancelled or failed.
type pageGate struct {
	*app.FakeBackend

	fail    bool
	entered chan struct{}
	once    sync.Once
}

func (b *pageGate) gate(ctx context.Context, token string) error {
	var start, total int

	n, _ := fmt.Sscanf(token, "%d/%d", &start, &total)
	if n != 2 || start == 0 {
		return nil // the first page (or a token of another form) is served
	}

	b.once.Do(func() { close(b.entered) })

	if b.fail {
		return errors.New("page refused (test)")
	}

	<-ctx.Done()

	return ctx.Err()
}

func (b *pageGate) ResultPage(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bigquery.GetQueryResultsResponse, error) {
	if err := b.gate(ctx, token); err != nil {
		return nil, err
	}

	return b.FakeBackend.ResultPage(ctx, job, token, maxRows)
}

func (b *pageGate) ResultPageRaw(ctx context.Context, job bq.JobRef, token string, maxRows int64) (*bq.RawPage, error) {
	if err := b.gate(ctx, token); err != nil {
		return nil, err
	}

	return b.FakeBackend.ResultPageRaw(ctx, job, token, maxRows)
}

// gatedRun runs a query whose first window stops after its first page:
// it has a grid and is still fetching.
func gatedRun(t *testing.T, fail bool) (*Shell, *app.Run) {
	t.Helper()

	fake := &app.FakeBackend{}
	be := &pageGate{FakeBackend: fake, fail: fail, entered: make(chan struct{})}
	s, _ := newCopyShellOver(t, fake, be)

	var r *app.Run

	onMain(t, func() {
		s.RunSQL("SELECT order_id, customer FROM orders LIMIT 30000")
		r = s.Results.Current()
	})

	select {
	case <-be.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not ask for its second page")
	}

	return s, r
}

// assertNoCopy checks neither menu offers Open in New Window for s's
// run, which has a grid, and the open path refuses it.
func assertNoCopy(t *testing.T, s *Shell, r *app.Run, what string) {
	t.Helper()

	waitMain(t, what+" in the panes", func() bool {
		snap, ok := s.Results.Snapshot()

		return ok && snap.Grid != nil && s.JSON.grid == snap.Grid
	})

	onMain(t, func() {
		snap := r.Snapshot()
		if snap.Grid == nil {
			t.Fatalf("%s: no grid (state %v): the check would be vacuous", what, snap.State)
		}

		if hasItem(s.Results.MenuItems(0, ""), openWindowTitle) || hasItem(s.JSON.MenuItems(0), openWindowTitle) ||
			hasItem(s.JSON.MenuItems(-1), openWindowTitle) {
			t.Errorf("%s (state %v): a menu offers Open in New Window", what, snap.State)
		}

		if !hasItem(s.Results.MenuItems(0, ""), "Copy Rows") {
			t.Errorf("%s: the Results menu is empty (control)", what)
		}

		if w := s.OpenResultsWindow(TabResults); w != nil {
			t.Errorf("%s (state %v): a results window opened", what, snap.State)
		}
	})
}

// TestResultsWindowOnlyFinishedRuns: runs that have rows but did not
// finish successfully offer no copy (user decision 2026-12-01).
func TestResultsWindowOnlyFinishedRuns(t *testing.T) {
	t.Run("fetching", func(t *testing.T) {
		s, r := gatedRun(t, false)
		assertNoCopy(t, s, r, "a run still fetching its first window")
		onMain(t, func() { r.Cancel() })
	})

	t.Run("cancelled", func(t *testing.T) {
		s, r := gatedRun(t, false)
		onMain(t, func() { r.Cancel() })
		waitDone(t, r)

		if st := r.Snapshot().State; st != app.RunCancelled {
			t.Fatalf("state %v, want cancelled", st)
		}

		assertNoCopy(t, s, r, "a run cancelled mid-fetch")
	})

	t.Run("failed", func(t *testing.T) {
		s, r := gatedRun(t, true)
		waitDone(t, r)

		if st := r.Snapshot().State; st != app.RunFailed {
			t.Fatalf("state %v, want failed", st)
		}

		assertNoCopy(t, s, r, "a run whose fetch failed")
	})
}

// TestResultsWindowParkedRun: a copy keeps a run the query panes parked
// and then let go, while an unshared parked run closes (control); a run
// still going when it is restored offers no copy until it finishes; and
// closing the copy frees the run.
func TestResultsWindowParkedRun(t *testing.T) {
	s, a, b := newPanesShell(t, &app.FakeBackend{})

	t.Cleanup(func() { onMain(t, func() { s.closeResultsWindows() }) })

	openOnMain(t, s, a)

	p := runShown(t, s, "SELECT order_id, customer FROM orders LIMIT 30000")

	w := openCopy(t, s, TabResults)
	if w == nil {
		t.Fatal("no copy of P")
	}

	openOnMain(t, s, b)

	if !slices.Contains(s.ParkedRuns(), p) || p.Owners() != 2 {
		t.Fatalf("P parked %v, owners %d", slices.Contains(s.ParkedRuns(), p), p.Owners())
	}

	q := runShown(t, s, "SELECT customer FROM orders LIMIT 20") // unshared

	openOnMain(t, s, a) // parks Q, restores P

	onMain(t, func() {
		if s.Results.Current() != p || s.OpenResultsWindow(TabJSON) != w || len(s.ResultsWindows()) != 1 {
			t.Error("the restored P did not bring its copy back")
		}

		s.DropParkedRuns() // Q, unshared: closes (control)
	})

	waitMain(t, "Q closed (control)", func() bool { _, err := q.Hold(); return errors.Is(err, app.ErrResultsClosed) })

	openOnMain(t, s, b) // parks P

	onMain(t, func() { s.DropParkedRuns() })

	if n := p.Owners(); n != 1 {
		t.Errorf("P's owners after the drop = %d, want 1 (the copy)", n)
	}

	rel, err := p.Hold()
	if err != nil {
		t.Fatalf("P after the drop: %v", err)
	}

	rel()

	before := gridRows(p.Snapshot().Grid)

	onMain(t, func() { w.Results().requestMore() })
	waitMain(t, "more rows of P in the copy", func() bool { return gridRows(p.Snapshot().Grid) > before })

	onMain(t, func() { objc.Msg(w.Window, "performClose:", objc.Nil) })
	waitMain(t, "P closed with its copy", func() bool { _, err := p.Hold(); return errors.Is(err, app.ErrResultsClosed) })

	// A run restored while still going offers no copy until it is done.
	openOnMain(t, s, a)

	var r *app.Run

	onMain(t, func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 50")
		r = s.Results.Current()
		s.OpenQuery(b)
		s.OpenQuery(a)

		if s.Results.Current() != r || !runGoing(r) {
			t.Errorf("not restored while going (restored %v, going %v)", s.Results.Current() == r, runGoing(r))
		} else if s.OpenResultsWindow(TabResults) != nil {
			t.Error("a run restored while going opened a copy")
		}
	})

	waitDone(t, r)

	onMain(t, func() {
		if s.Results.Current() != r || s.OpenResultsWindow(TabResults) == nil {
			t.Error("the restored run, now finished, opened no copy")
		}
	})
}

// TestMenuFollowsClosedWindow: closing the window the main menu is bound
// to rebinds it, even when no other editor window becomes main.
func TestMenuFollowsClosedWindow(t *testing.T) {
	s, _ := newCopyShell(t)

	var w *Shell

	onMain(t, func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(20*time.Second) {
		t.Fatal("no second window")
	}

	onMain(t, func() {
		s.last = w
		s.RebuildMenus()

		if s.menuShell != w {
			t.Fatal("the menu is not bound to the second window (control)")
		}

		objc.Msg(w.Window, "performClose:", objc.Nil)
	})

	waitMain(t, "the second window closed", w.Closed)

	onMain(t, func() {
		if s.menuShell == w || s.menuShell == nil {
			t.Errorf("menu still bound to the closed window (%v) or to none", s.menuShell == w)
		}
	})
}

// menuItemNamed finds menu ▸ title in the main menu, or the first item of
// its submenu when sub is set.
func menuItemNamed(nsApp objc.ID, menu, title string, sub bool) objc.ID {
	for _, it := range objc.ArrayItems(objc.Msg(objc.Msg(nsApp, "mainMenu"), "itemArray")) {
		m := objc.Msg(it, "submenu")
		if m == objc.Nil || objc.GoString(objc.Msg(m, "title")) != menu {
			continue
		}

		item := objc.Msg(m, "itemWithTitle:", objc.String(title))
		if item == objc.Nil || !sub {
			return item
		}

		items := objc.ArrayItems(objc.Msg(objc.Msg(item, "submenu"), "itemArray"))
		if len(items) == 0 {
			return objc.Nil
		}

		return items[0]
	}

	return objc.Nil
}

// TestMenuGateIDs checks which command the gate sees for real main menu
// items: a command item its own ID, an Export Results format its
// submenu's, and an AppKit item (whose default identifier is its action)
// none.
func TestMenuGateIDs(t *testing.T) {
	s, _ := newCopyShell(t)

	onMain(t, func() {
		s.RebuildMenus()

		cases := []struct {
			menu, title string
			sub         bool
			want        string
		}{
			{"Query", "Run", false, "bqui.run"},
			{"Query", "Export Results", true, app.MenuExportResults},
			{"Edit", "Copy", false, ""},
			{"View", "Hide Editor and Results", false, "bqui.toggleContent"},
		}

		for _, c := range cases {
			item := menuItemNamed(s.NSApp, c.menu, c.title, c.sub)
			if item == objc.Nil {
				t.Fatalf("no %s ▸ %s", c.menu, c.title)
			}

			if got := gatedID(item); got != c.want {
				t.Errorf("%s ▸ %s (sub %v): gated as %q, want %q", c.menu, c.title, c.sub, got, c.want)
			}
		}
	})
}

// TestMenuBquiIDsGated walks the real main menu: every item whose
// identifier names a bqui command or menu ("bqui.") must be one the
// results-window gate knows, or a copy being key would leave it enabled
// and bindItems would drop its key. View ▸ Hide Editor and Results
// keeps its ⌃⌘E (control: the walk reaches it).
func TestMenuBquiIDsGated(t *testing.T) {
	s, _ := newCopyShell(t)

	onMain(t, func() {
		s.RebuildMenus()

		var (
			ids  []string
			walk func(menu objc.ID, depth int)
		)

		walk = func(menu objc.ID, depth int) {
			if menu == objc.Nil || depth > 4 {
				return
			}

			for _, it := range objc.ArrayItems(objc.Msg(menu, "itemArray")) {
				if id := objc.GoString(objc.Msg(it, "identifier")); strings.HasPrefix(id, "bqui.") {
					ids = append(ids, id)

					if !app.GatedMenuID(id) {
						t.Errorf("menu item %q (%s) is not gated", objc.GoString(objc.Msg(it, "title")), id)
					}
				}

				walk(objc.Msg(it, "submenu"), depth+1)
			}
		}

		walk(objc.Msg(s.NSApp, "mainMenu"), 0)

		if !slices.Contains(ids, "bqui.toggleContent") || !slices.Contains(ids, "bqui.run") {
			t.Errorf("the walk missed known items: %q", ids)
		}

		item := menuItemNamed(s.NSApp, "View", "Hide Editor and Results", false)
		key := objc.GoString(objc.Msg(item, "keyEquivalent"))
		mods := objc.Send[uint64](item, "keyEquivalentModifierMask") & (appkit.ModShift | appkit.ModControl | appkit.ModOption | appkit.ModCommand)

		if key != "e" || mods != appkit.ModControl|appkit.ModCommand {
			t.Errorf("View ▸ Hide Editor and Results key %q mods %#x, want ⌃⌘E", key, mods)
		}

		if app.ResultsWindowRole("bqui.toggleContent") != app.RoleNone {
			t.Error("Hide Editor and Results acts on a results window")
		}
	})
}
