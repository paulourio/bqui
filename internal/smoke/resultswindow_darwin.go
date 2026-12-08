//go:build darwin

package smoke

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"
	"weak"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	openWindowItem = "Open in New Window"
	// The copy's run spills and pauses with More (REST paging); the main
	// window then runs B and C.
	copyQueryA = "SELECT order_id, customer FROM orders LIMIT 30000"
	copyQueryB = "SELECT customer FROM orders LIMIT 20"
	copyQueryC = "SELECT order_id FROM orders LIMIT 7"
	// resultsWindowCycles is how many times the cycles flow opens and
	// closes a copy of one run.
	resultsWindowCycles = 20
	// copyFormattedValue copies a cell in its column's format, here
	// copyFormat on order_id (the first value, 1, reads 100%).
	copyFormattedValue = "Copy Formatted Value"
	copyFormat         = "Percentage"
	// toggleContentItem acts on the editor window's layout: the gate
	// disables it while a copy is key.
	toggleContentItem = "Hide Editor and Results"
)

type resultsWindowResult struct {
	Ran bool

	// Menus: the main Results and JSON menus offer the item; the preview
	// and the copy's own panes do not.
	ResultsMenu, JSONMenu, JSONMenuNoRow bool
	PreviewMenu, CopyMenu                bool

	// Open from the Results menu.
	Opened, OwnersOpen int
	SameRun            bool
	Labels             []string
	Title, StartedAt   string
	Header             app.ResultsHeader
	CopyIconOnly       bool   // the header copy button shows its icon, no title
	CopyTip            string // and its tooltip
	JobID              string
	OnResults          bool

	CopiedID, CopyMarkerGone bool

	// A second open of the same run (from the JSON menu) focuses it.
	FocusCount, FocusOwners int
	FocusKey, FocusJSON     bool

	// After B in the main window.
	MainB, CopyA, CopyMore, SpillKept, HeldA bool
	SpillA                                   string

	MoreBefore, MoreAfter int64

	DrawerClosedBefore, DrawerOpen, DrawerJSON bool
	DrawerTitle, MainTitle                     string
	// DetailsEmpty is the main inspector's Details note for the marker,
	// which has no sections.
	DetailsEmpty shownText

	// Copies of A and B while main shows C.
	Repeat bool

	// Closing copy 1.
	Closed, SpillGone, HoldRefused, BReadable bool

	// Keys on copy 2.
	Active                        bool
	Key                           bool
	ZoomCopy, ZoomMainBefore      int
	ZoomCopyBefore, ZoomMainAfter int
	RunKept, CopyKeptB            bool
	RunEnabled, ZoomEnabled       bool
	ExportEnabled, ThemeEnabled   bool
	ToggleEnabled, ToggleAfter    bool // View ▸ Hide Editor and Results while the copy is key, after it closed
	ClosedByKey                   bool
	CapBelow, CapCount            int
	CapRefused                    bool
	CapStatus                     string
	ThemeSame                     bool
	Left                          int

	// Copy as Image on a copy's chart and graph.
	ImageCopy   imageCopy
	ImageNotice string
	GraphCopy   imageCopy

	// The copy's Copy items: what each put on the pasteboard over the
	// marker ("" when it left the marker); NoExport: no Export or Open in
	// Excel item.
	Copies   map[string]string
	NoExport bool
	// FormatSet and FormatReset: order_id got copyFormat for Copy
	// Formatted Value, and lost it after.
	FormatSet, FormatReset bool

	Parked resultsParkedResult

	// A run stopped while its first window loads (it has rows) offers no
	// copy, while fetching or once cancelled.
	Unfinished resultsUnfinishedResult

	// The main menu after editor window 2 closes and a copy becomes main
	// in between, then editor window 1 runs a query; the control has no
	// copy.
	Binding, BindingControl resultsMenuBinding
}

type resultsUnfinishedResult struct {
	Seen                         bool // the run was seen fetching with rows
	FetchingItem, FetchingOpened bool
	State                        string
	CancelledItem, CancelledOpen bool
	Rows                         bool // the cancelled run has rows (not vacuous)
	Err                          string
}

type resultsMenuBinding struct {
	MainAfterClose string
	States         map[string]commandState
	Err            string
}

// resultsParkedResult is a copy of a run the query panes parked and then
// let go: the copy keeps it, and frees it on close.
type resultsParkedResult struct {
	Err                          string
	OwnersParked                 int
	Parked, Refocused            bool
	OwnersDropped                int
	CopyKeeps, Held, SpillKept   bool
	RowsBefore, RowsAfter        int64
	Closed, ClosedRun, SpillGone bool

	// A run parked and restored while still running, then finished.
	RestoredGoing, GoingOpened   bool
	FinishedItem, FinishedOpened bool
}

// hasOpenWindow reports whether a context menu offers Open in New Window.
func hasOpenWindow(items []appkit.MenuItem) bool {
	return slices.ContainsFunc(items, func(it appkit.MenuItem) bool { return it.Title == openWindowItem })
}

// runQuery runs sql in s and waits for it.
func runQuery(s *ui.Shell, sql string) *app.Run {
	return waitRun(s, func() { s.RunSQL(sql) })
}

// lastResultsWindow is the newest results window (nil: none).
func lastResultsWindow(s *ui.Shell) *ui.ResultsWindow {
	ws := s.ResultsWindows()
	if len(ws) == 0 {
		return nil
	}

	return ws[len(ws)-1]
}

func closeResultsWindow(w *ui.ResultsWindow) bool {
	onMain(func() { objc.Msg(w.Window, "performClose:", objc.Nil) })

	return waitMain(loadTimeout, w.Closed)
}

func closeResultsWindows(s *ui.Shell) int {
	for _, w := range s.ResultsWindows() {
		closeResultsWindow(w)
	}

	var n int

	onMain(func() { n = len(s.ResultsWindows()) })

	return n
}

// resultsWindowFlow opens copies of runs in results windows and checks
// what they keep, share and free.
func resultsWindowFlow(s *ui.Shell, dir string) resultsWindowResult {
	var r resultsWindowResult

	defer func() { r.Left = closeResultsWindows(s) }()

	spillsBefore := resultSpills(dir)

	a := runQuery(s, copyQueryA)
	if a == nil {
		return r
	}

	r.Ran = waitMain(loadTimeout, func() bool { snap := a.Snapshot(); return snap.More && !snap.LoadingMore })

	for _, f := range resultSpills(dir) {
		if !slices.Contains(spillsBefore, f) {
			r.SpillA = f
		}
	}

	w := resultsWindowOpen(s, a, &r)
	if w == nil {
		return r
	}

	b := resultsWindowKeeps(s, dir, a, w, &r)

	resultsWindowDrawer(s, w, &r)
	resultsWindowImage(s, dir, w, &r)
	resultsWindowCopies(w, &r)

	// A copy of B, then C in the main window.
	onMain(func() { s.Results.RunMenuItem(openWindowItem, 0, "") })

	w2 := lastResultsWindow(s)
	c := runQuery(s, copyQueryC)

	onMain(func() {
		r.Repeat = w2 != nil && w2 != w && w2.Run() == b && w.Run() == a && c != nil && s.Results.Current() == c
	})

	// Closing copy 1 frees A; B stays readable in copy 2.
	r.Closed = closeResultsWindow(w)
	r.SpillGone = waitMain(loadTimeout, func() bool { return r.SpillA != "" && !slices.Contains(resultSpills(dir), r.SpillA) })
	_, err := a.Hold()
	r.HoldRefused = errors.Is(err, app.ErrResultsClosed)

	if b != nil {
		if rel, err := b.Hold(); err == nil {
			r.BReadable = true

			rel()
		}
	}

	if w2 != nil {
		resultsWindowKeys(s, w2, c, b, &r)
	}

	r.Parked = resultsWindowParked(s, dir)
	r.Unfinished = resultsWindowUnfinished(s)
	r.Binding, r.BindingControl = resultsWindowMenuBinding(s, true), resultsWindowMenuBinding(s, false)

	resultsWindowCap(s, &r)
	resultsWindowTheme(s, &r)

	return r
}

// resultsWindowImage copies the copy's chart as an image: the panes are
// the editor window's, so Copy as Image works there too.
func resultsWindowImage(s *ui.Shell, dir string, w *ui.ResultsWindow, r *resultsWindowResult) {
	onMain(func() { w.SelectTab(ui.TabChart) })

	if !waitMain(loadTimeout, func() bool { return w.Chart().CanCopyImage() }) {
		r.ImageCopy.Err = "the copy drew no chart"

		onMain(func() { w.SelectTab(ui.TabResults) })

		return
	}

	var size appkit.Size

	onMain(func() {
		w.Chart().MouseExited()
		size = w.Chart().ImageSize()
	})

	r.ImageCopy = copyImageVia(s, dir, "copied-copy-chart.png", w.Chart().CopyButton(), w.Chart().Canvas, w.Chart().Canvas, size)
	onMain(func() {
		r.ImageNotice = w.Notice()
		w.SelectTab(ui.TabGraph)
	})

	var graph appkit.Size

	onMain(func() {
		l := w.Graph().Layout()
		graph = appkit.Size{Width: l.Width, Height: l.Height}
	})

	r.GraphCopy = copyImageVia(s, dir, "copied-copy-graph.png", w.Graph().Copy, w.Graph().Canvas, w.Graph().Canvas, graph)
	onMain(func() { w.SelectTab(ui.TabResults) })
}

// copyItems are the copy's Results and JSON menu items that copy, with
// the row and column they are run on. Copy as Image puts a PNG on the
// pasteboard; Copy Formatted Value needs a column format, which the
// flow sets on order_id (c0) while it copies.
var copyItems = []struct {
	json         bool
	title, colum string
}{
	{false, "Copy Rows", ""},
	{false, ui.CopyRowJSONPath, ""},
	{false, ui.CopyRowIndentedPath, ""},
	{false, ui.CopyRowsNDJSONPath, ""},
	{false, ui.CopyAllPath, ""},
	{false, ui.CopyAllNDJSONPath, ""},
	{false, "Copy Cell Value", "c0"},
	{false, copyFormattedValue, "c0"},
	{false, copyTableImage, ""},
	{true, "Copy Row as JSON", ""},
	{true, "Copy Row as Indented JSON", ""},
	{true, "Copy All as NDJSON", ""},
}

// resultsWindowCopies runs every Copy item of the copy's Results and JSON
// menus over a marker on the pasteboard: each must replace it.
func resultsWindowCopies(w *ui.ResultsWindow, r *resultsWindowResult) {
	r.Copies = map[string]string{}

	onMain(func() {
		r.NoExport = true

		for _, it := range w.Results().MenuItems(0, "c0") {
			// The Copy submenu stays; Export Results is a submenu too.
			if strings.Contains(it.Title, "Excel") || strings.HasPrefix(it.Title, "Export") {
				r.NoExport = false
			}
		}

		w.SelectTab(ui.TabResults)
		w.Results().Table.SelectRows(0, 1)
		r.FormatSet = w.Results().RunHeaderMenuItem(0, "Format", copyFormat)
	})

	defer onMain(func() { r.FormatReset = w.Results().RunHeaderMenuItem(0, "Reset Column") })

	for _, it := range copyItems {
		key := it.title
		if it.json {
			key = "JSON " + key
		}

		var ran bool

		onMain(func() {
			appkit.CopyToPasteboard(copyMarker)

			if it.json {
				ran = w.JSON().RunMenuItem(it.title, 0)
			} else {
				ran = w.Results().RunMenuItem(it.title, 0, it.colum)
			}
		})

		waitMain(loadTimeout, func() bool { return !w.Results().CopyBusy() })

		r.Copies[key] = pastedCopy(ran, it.title == copyTableImage)
	}
}

// pastedCopy is what a Copy item put on the pasteboard over the marker
// ("" when it did not run or left the marker): its text, or for an image
// the PNG's size, waited for.
func pastedCopy(ran, image bool) string {
	if !ran {
		return ""
	}

	var got string

	if image {
		waitMain(loadTimeout, func() bool {
			if png := appkit.PasteboardData("public.png"); len(png) > 0 {
				got = fmt.Sprintf("%d bytes of PNG", len(png))
			}

			return got != ""
		})

		return got
	}

	onMain(func() {
		if s := appkit.PasteboardString(); s != copyMarker {
			got = s
		}
	})

	return got
}

// resultsWindowParked runs P in a query of a new workbook, opens P's copy,
// switches to another query (P parks), reopens the first (P comes back:
// the copy only comes to the front), switches again and drops the parked
// runs. The copy keeps P and loads more of it; closing the copy closes P.
func resultsWindowParked(s *ui.Shell, dir string) resultsParkedResult {
	var (
		r            resultsParkedResult
		pathA, pathB string
	)

	before := resultSpills(dir)

	onMain(func() {
		s.NewWorkbook()

		a, ok := s.Workspace.CurrentQuery()
		if !ok {
			return
		}

		s.NewQueryIn(a.Workbook)

		b, _ := s.Workspace.CurrentQuery()
		pathA, pathB = a.Path, b.Path
		s.OpenLibraryQuery(pathA)
	})

	if pathA == "" || pathB == "" || pathA == pathB {
		r.Err = fmt.Sprintf("could not make two queries (%q, %q)", pathA, pathB)

		return r
	}

	p := runQuery(s, copyQueryA)
	if p == nil || !waitMain(loadTimeout, func() bool { snap := p.Snapshot(); return snap.More && !snap.LoadingMore }) {
		r.Err = "P did not pause with more rows"

		return r
	}

	spill := ""

	for _, f := range resultSpills(dir) {
		if !slices.Contains(before, f) {
			spill = f
		}
	}

	var w *ui.ResultsWindow

	onMain(func() {
		w = s.OpenResultsWindow(ui.TabResults)
		s.OpenLibraryQuery(pathB)
		r.Parked = slices.Contains(s.ParkedRuns(), p)
		r.OwnersParked = p.Owners()

		// Back to the first query: P is shown again, and opening it once
		// more only brings its copy to the front.
		s.OpenLibraryQuery(pathA)
		again := s.OpenResultsWindow(ui.TabResults)
		r.Refocused = s.Results.Current() == p && again == w && len(s.ResultsWindows()) == 1

		s.OpenLibraryQuery(pathB)
		s.DropParkedRuns()
		r.OwnersDropped = p.Owners()
		r.CopyKeeps = w != nil && w.Run() == p && w.Results().Current() == p
		r.SpillKept = spill != "" && slices.Contains(resultSpills(dir), spill)

		if rel, err := p.Hold(); err == nil {
			r.Held = true

			rel()
		}

		r.RowsBefore = gridRowsOf(p.Snapshot())
		w.Results().Table.ScrollToEnd()
	})

	if w == nil {
		r.Err = "no copy opened"

		return r
	}

	waitMain(loadTimeout, func() bool { return gridRowsOf(p.Snapshot()) > r.RowsBefore })
	onMain(func() { r.RowsAfter = gridRowsOf(p.Snapshot()) })

	r.Closed = closeResultsWindow(w)
	r.SpillGone = waitMain(loadTimeout, func() bool { return spill != "" && !slices.Contains(resultSpills(dir), spill) })
	_, err := p.Hold()
	r.ClosedRun = errors.Is(err, app.ErrResultsClosed)

	resultsWindowParkedGoing(s, pathA, pathB, &r)

	return r
}

// resultsWindowParkedGoing parks and restores a run while it still runs:
// it offers no copy; once it has finished, it does.
func resultsWindowParkedGoing(s *ui.Shell, pathA, pathB string, r *resultsParkedResult) {
	var going *app.Run

	onMain(func() {
		s.OpenLibraryQuery(pathA)
		s.RunSQL(copyQueryC)
		going = s.Results.Current()
		s.OpenLibraryQuery(pathB)
		s.OpenLibraryQuery(pathA)
		r.RestoredGoing = going != nil && s.Results.Current() == going && runGoingSnap(going.Snapshot())
		r.GoingOpened = s.OpenResultsWindow(ui.TabResults) != nil
	})

	if going != nil {
		waitMain(loadTimeout, func() bool { return going.Snapshot().State == app.RunDone })

		var fw *ui.ResultsWindow

		onMain(func() {
			r.FinishedItem = hasOpenWindow(s.Results.MenuItems(0, ""))
			fw = s.OpenResultsWindow(ui.TabResults)
		})

		r.FinishedOpened = fw != nil
		if fw != nil {
			closeResultsWindow(fw)
		}
	}
}

// resultsWindowUnfinished stops a run while its first window loads (the
// fake backend answers each page after a delay), when it already has
// rows: no copy is offered while it fetches, nor once it is cancelled.
func resultsWindowUnfinished(s *ui.Shell) resultsUnfinishedResult {
	var r resultsUnfinishedResult

	var run *app.Run

	onMain(func() {
		s.RunSQL("SELECT order_id, customer FROM orders LIMIT 30000")
		run = s.Results.Current()
	})

	if run == nil {
		r.Err = "no run"

		return r
	}

	r.Seen = waitMain(loadTimeout, func() bool {
		snap := run.Snapshot()
		if snap.State != app.RunFetching || snap.Grid == nil {
			return snap.State != app.RunRunning && snap.State != app.RunFetching // ended: give up
		}

		// Still fetching, with rows, on the main thread: check, then stop.
		r.FetchingItem = hasOpenWindow(s.Results.MenuItems(0, "")) || hasOpenWindow(s.JSON.MenuItems(-1))
		r.FetchingOpened = s.OpenResultsWindow(ui.TabResults) != nil
		r.Rows = true
		s.Stop()

		return true
	}) && r.Rows

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
	}

	onMain(func() {
		snap := run.Snapshot()
		r.State = snap.State.String()
		r.Rows = r.Rows && snap.Grid != nil
		r.CancelledItem = hasOpenWindow(s.Results.MenuItems(0, "")) || hasOpenWindow(s.JSON.MenuItems(-1))
		r.CancelledOpen = s.OpenResultsWindow(ui.TabResults) != nil
	})

	return r
}

// resultsWindowMenuBinding opens editor window 2, closes it (with a copy
// open, the copy becomes main in between), brings window 1 back and runs
// a query there: the main menu must follow window 1, as its toolbar does.
func resultsWindowMenuBinding(s *ui.Shell, withCopy bool) resultsMenuBinding {
	var r resultsMenuBinding

	if withCopy {
		if runQuery(s, copyQueryC) == nil {
			r.Err = "no run"

			return r
		}

		var cw *ui.ResultsWindow

		onMain(func() { cw = s.OpenResultsWindow(ui.TabResults) })

		if cw == nil {
			r.Err = "no copy"

			return r
		}

		defer closeResultsWindow(cw)
	}

	w := openWindow(s)
	if w == nil {
		r.Err = "no second window"

		return r
	}

	waitMain(loadTimeout, func() bool { return objc.Msg(s.NSApp, "mainWindow") == w.Window })

	if !closeWindow(w) {
		r.Err = "the second window did not close"

		return r
	}

	time.Sleep(500 * time.Millisecond)

	onMain(func() {
		switch m := objc.Msg(s.NSApp, "mainWindow"); m {
		case s.Window:
			r.MainAfterClose = "editor 1"
		case objc.Nil:
			r.MainAfterClose = "none"
		default:
			r.MainAfterClose = objc.GoString(objc.Msg(m, "title"))
		}

		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitMain(loadTimeout, func() bool { return objc.Msg(s.NSApp, "mainWindow") == s.Window })
	time.Sleep(500 * time.Millisecond)

	onMain(func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 10")
		r.States = commandStates(s)
		s.Stop()
	})

	waitMain(loadTimeout, func() bool { return !strings.HasPrefix(s.Status(), "Running") })

	return r
}

// menuOn reads the real main menu: whether menu's item is enabled after
// AppKit validates it.
func menuOn(s *ui.Shell, menu, item string) bool {
	on, found := appkit.MenuItemEnabled(s.NSApp, menu, item)

	return on && found
}

// subMenuItemOn validates menu ▸ sub and reports whether its i-th item is
// enabled.
func subMenuItemOn(nsApp objc.ID, menu, sub string, i int) bool {
	for _, it := range objc.ArrayItems(objc.Msg(objc.Msg(nsApp, "mainMenu"), "itemArray")) {
		m := objc.Msg(it, "submenu")
		if m == objc.Nil || objc.GoString(objc.Msg(m, "title")) != menu {
			continue
		}

		si := objc.Msg(m, "itemWithTitle:", objc.String(sub))
		if si == objc.Nil {
			return false
		}

		sm := objc.Msg(si, "submenu")
		objc.Msg(sm, "update")

		items := objc.ArrayItems(objc.Msg(sm, "itemArray"))

		return i < len(items) && objc.Send[bool](items[i], "isEnabled")
	}

	return false
}

// resultsWindowOpen checks the menus, opens a copy of A from the Results
// menu, copies its job ID and opens A again from the JSON menu.
func resultsWindowOpen(s *ui.Shell, a *app.Run, r *resultsWindowResult) *ui.ResultsWindow {
	onMain(func() {
		r.ResultsMenu = hasOpenWindow(s.Results.MenuItems(0, ""))
		r.JSONMenu = hasOpenWindow(s.JSON.MenuItems(0))
		r.JSONMenuNoRow = hasOpenWindow(s.JSON.MenuItems(-1))
		r.PreviewMenu = s.Inspector.PreviewPane().OpenWindow != nil
		s.Results.RunMenuItem(openWindowItem, 0, "")
	})

	w := lastResultsWindow(s)
	if w == nil {
		return nil
	}

	snapA := a.Snapshot()

	onMain(func() {
		r.Opened = len(s.ResultsWindows())
		r.OwnersOpen = a.Owners()
		r.SameRun = w.Run() == a && w.Results().Current() == a
		r.Labels = w.TabLabels()
		r.Title = w.Title()
		r.StartedAt = snapA.Started.Format("15:04:05")
		r.Header = w.Header()
		r.CopyIconOnly = objc.Send[int64](w.CopyButton(), "imagePosition") == nsImageOnly &&
			objc.Msg(w.CopyButton(), "image") != objc.Nil
		r.CopyTip = objc.GoString(objc.Msg(w.CopyButton(), "toolTip"))
		r.OnResults = w.Selected() == ui.TabResults
		r.CopyMenu = hasOpenWindow(w.Results().MenuItems(0, "")) || hasOpenWindow(w.JSON().MenuItems(0))

		if snapA.Job != nil {
			r.JobID = snapA.Job.JobID
		}

		appkit.CopyToPasteboard(copyMarker)
		w.ClickCopy()
		pasted := appkit.PasteboardString()
		r.CopiedID = pasted == r.JobID && r.JobID != ""
		r.CopyMarkerGone = pasted != copyMarker
	})

	// A second open of A from the JSON menu brings the copy back.
	onMain(func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.JSON.RunMenuItem(openWindowItem, 0)
	})
	r.FocusKey = waitMain(loadTimeout, func() bool { return objc.Msg(s.NSApp, "keyWindow") == w.Window })
	onMain(func() {
		r.FocusCount = len(s.ResultsWindows())
		r.FocusOwners = a.Owners()
		r.FocusJSON = w.Selected() == ui.TabJSON
		w.SelectTab(ui.TabResults)
	})

	return w
}

// resultsWindowKeeps runs B in the main window and checks the copy keeps
// A and loads more of it.
func resultsWindowKeeps(s *ui.Shell, dir string, a *app.Run, w *ui.ResultsWindow, r *resultsWindowResult) *app.Run {
	b := runQuery(s, copyQueryB)

	onMain(func() {
		r.MainB = b != nil && s.Results.Current() == b && b.Snapshot().TotalRows == 20
		r.CopyA = w.Run() == a && w.Results().Current() == a
		r.CopyMore = a.Snapshot().More
		r.SpillKept = r.SpillA != "" && slices.Contains(resultSpills(dir), r.SpillA)

		if rel, err := a.Hold(); err == nil {
			r.HeldA = true

			rel()
		}

		r.MoreBefore, _, _ = a.Snapshot().Grid.Size()
		w.Results().Table.ScrollToEnd()
	})

	waitMain(loadTimeout, func() bool { n, _, _ := a.Snapshot().Grid.Size(); return n > r.MoreBefore })
	onMain(func() { r.MoreAfter, _, _ = a.Snapshot().Grid.Size() })

	return b
}

func resultsWindowDrawer(s *ui.Shell, w *ui.ResultsWindow, r *resultsWindowResult) {
	onMain(func() {
		s.Inspector.ShowSections("smoke marker", "", nil)
		r.DetailsEmpty.Text, r.DetailsEmpty.Shown = s.Inspector.DetailsEmptyText()
		r.DrawerClosedBefore = !w.DrawerOpen()
		w.SelectTab(ui.TabResults)
		w.Results().InspectCell(0, 0)
		r.DrawerOpen = w.DrawerOpen()
		r.DrawerTitle = w.DrawerTitle()
		w.SelectTab(ui.TabJSON)
	})

	r.DrawerJSON = waitMain(loadTimeout, w.DrawerShowsJSON)

	onMain(func() {
		r.MainTitle = s.Inspector.Current().Name
		w.SelectTab(ui.TabResults)
	})
}

func resultsWindowKeys(s *ui.Shell, w2 *ui.ResultsWindow, c, b *app.Run, r *resultsWindowResult) {
	r.Active = activateApp(s).Active

	onMain(func() { objc.Msg(w2.Window, "makeKeyAndOrderFront:", objc.Nil) })
	r.Key = waitMain(loadTimeout, func() bool { return objc.Msg(s.NSApp, "keyWindow") == w2.Window })

	onMain(func() {
		r.ZoomCopyBefore, r.ZoomMainBefore = w2.ZoomLevel(), s.Zoom().Level(app.ZoomResults)
		sendKeyTo(s, w2.Window, "=", appkit.ModCommand)
	})
	waitMain(loadTimeout, func() bool { return w2.ZoomLevel() != r.ZoomCopyBefore })

	onMain(func() {
		r.ZoomCopy, r.ZoomMainAfter = w2.ZoomLevel(), s.Zoom().Level(app.ZoomResults)
		r.RunEnabled = menuOn(s, "Query", "Run")
		r.ZoomEnabled = menuOn(s, "View", "Zoom In")
		r.ExportEnabled = subMenuItemOn(s.NSApp, "Query", "Export Results", 0)
		r.ThemeEnabled = menuOn(s, "View", "Theme") // app-wide: stays enabled (control)
		r.ToggleEnabled = menuOn(s, "View", toggleContentItem)
		sendKeyTo(s, w2.Window, "\r", appkit.ModCommand)
	})

	time.Sleep(300 * time.Millisecond) // a run would have started by now

	onMain(func() {
		r.RunKept = s.Results.Current() == c
		r.CopyKeptB = w2.Run() == b
		sendKeyTo(s, w2.Window, "w", appkit.ModCommand)
	})

	r.ClosedByKey = waitMain(loadTimeout, w2.Closed)

	// Control: with the copy gone the editor window's item is enabled.
	r.ToggleAfter = waitMain(loadTimeout, func() bool { return menuOn(s, "View", toggleContentItem) })
}

func resultsWindowCap(s *ui.Shell, r *resultsWindowResult) {
	closeResultsWindows(s)

	for i := range ui.MaxResultsWindows {
		if runQuery(s, fmt.Sprintf("SELECT order_id FROM orders LIMIT %d", 11+i)) == nil {
			return
		}

		onMain(func() { s.Results.RunMenuItem(openWindowItem, 0, "") })

		if i == ui.MaxResultsWindows-1 {
			onMain(func() { r.CapBelow = len(s.ResultsWindows()) })
		}
	}

	if runQuery(s, "SELECT order_id FROM orders LIMIT 99") == nil {
		return
	}

	onMain(func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Results.RunMenuItem(openWindowItem, 0, "")
		r.CapCount = len(s.ResultsWindows())
		r.CapStatus = s.Bar.Message().Text
		r.CapRefused = r.CapCount == ui.MaxResultsWindows && strings.Contains(r.CapStatus, "results windows open")
	})
}

func resultsWindowTheme(s *ui.Shell, r *resultsWindowResult) {
	w := lastResultsWindow(s)
	if w == nil {
		return
	}

	var before string

	onMain(func() {
		before = s.Theme.Name
		s.ApplyTheme("Midnight")
		k1, k2 := w.JSON().KeyColor(), s.JSON.KeyColor()
		r.ThemeSame = k1 != objc.Nil && k2 != objc.Nil && objc.Send[bool](k1, "isEqual:", k2)
		s.ApplyTheme(before)
	})
}

// nsImageOnly is NSCellImagePosition's image-only value: the button
// shows its icon and no title.
const nsImageOnly int64 = 1

func resultsWindowChecks(rep *Report, r resultsWindowResult) {
	rep.check("results-window-menu", r.Ran && r.ResultsMenu && r.JSONMenu && r.JSONMenuNoRow && !r.PreviewMenu && !r.CopyMenu,
		"ran A %v; Results menu %v, JSON menu %v (no row %v); controls: preview %v, the copy's own %v",
		r.Ran, r.ResultsMenu, r.JSONMenu, r.JSONMenuNoRow, r.PreviewMenu, r.CopyMenu)

	wantLabels := []string{"Results", "JSON", "Chart", "Plan", "Graph", "Job"}
	// A results window shows one run: it has no Lineage or Diags tab.
	rep.check("results-window-open", r.Opened == 1 && r.OwnersOpen == 2 && r.SameRun && slices.Equal(r.Labels, wantLabels) &&
		!slices.Contains(r.Labels, "Lineage") && !slices.Contains(r.Labels, "Diags") &&
		strings.HasPrefix(r.Title, "Results — ") && strings.HasSuffix(r.Title, r.StartedAt) &&
		r.Header == app.ResultsHeader{Label: "Job ID", Value: r.JobID, CanCopy: true} && r.OnResults,
		"%d windows, owners %d, shows A %v, tabs %q, title %q (started %s), header %+v (job %q), on Results %v",
		r.Opened, r.OwnersOpen, r.SameRun, r.Labels, r.Title, r.StartedAt, r.Header, r.JobID, r.OnResults)
	rep.check("results-window-copy-id", r.CopiedID && r.CopyMarkerGone && r.CopyIconOnly && r.CopyTip == "Copy ID",
		"copied the job ID %v (marker replaced %v); icon only %v, tooltip %q", r.CopiedID, r.CopyMarkerGone, r.CopyIconOnly, r.CopyTip)
	rep.check("results-window-focus", r.FocusCount == 1 && r.FocusKey && r.FocusJSON && r.FocusOwners == 2,
		"second open of A: %d windows, copy key %v, JSON tab %v, owners %d", r.FocusCount, r.FocusKey, r.FocusJSON, r.FocusOwners)
	rep.check("results-window-keeps-run", r.MainB && r.CopyA && r.CopyMore && r.SpillKept && r.HeldA,
		"main shows B %v; copy shows A %v with More %v; A's spill file %q kept %v; A held %v",
		r.MainB, r.CopyA, r.CopyMore, r.SpillA, r.SpillKept, r.HeldA)
	rep.check("results-window-load-more", r.MoreAfter > r.MoreBefore, "copy rows %d → %d", r.MoreBefore, r.MoreAfter)
	rep.check("results-window-drawer", r.DrawerClosedBefore && r.DrawerOpen && r.DrawerTitle == "Row 1" && r.DrawerJSON && r.MainTitle == "smoke marker",
		"drawer closed before %v, open %v, title %q, JSON %v; main inspector %q", r.DrawerClosedBefore, r.DrawerOpen, r.DrawerTitle, r.DrawerJSON, r.MainTitle)
	rep.check("inspector-details-empty", r.DetailsEmpty == shownText{"No details to show.", true},
		"Details for an object without sections: note %+v", r.DetailsEmpty)
	rep.check("results-window-repeat", r.Repeat, "copies of A and B while main shows C: %v", r.Repeat)
	rep.check("results-window-frees", r.Closed && r.SpillGone && r.HoldRefused && r.BReadable,
		"closed %v, A's spill file gone %v, A refused %v; B readable %v", r.Closed, r.SpillGone, r.HoldRefused, r.BReadable)
	rep.check("results-window-keys", r.Active && r.Key && r.ZoomCopy == r.ZoomCopyBefore+1 && r.ZoomMainAfter == r.ZoomMainBefore &&
		r.RunKept && r.CopyKeptB && r.ZoomEnabled && r.ClosedByKey,
		"active %v, copy key %v; ⌘= copy %d → %d, main %d → %d; ⌘↩ left main %v, copy on B %v; menu Zoom In enabled %v; ⌘W closed %v",
		r.Active, r.Key, r.ZoomCopyBefore, r.ZoomCopy, r.ZoomMainBefore, r.ZoomMainAfter, r.RunKept, r.CopyKeptB, r.ZoomEnabled, r.ClosedByKey)
	rep.check("results-window-menu-gate", !r.RunEnabled && !r.ExportEnabled && !r.ToggleEnabled && r.ThemeEnabled && r.ToggleAfter,
		"the real main menu while a copy is key: Query ▸ Run enabled %v, Query ▸ Export Results ▸ first format enabled %v, "+
			"View ▸ %s enabled %v; controls: View ▸ Theme enabled %v, View ▸ %s enabled once the copy closed %v",
		r.RunEnabled, r.ExportEnabled, toggleContentItem, r.ToggleEnabled, r.ThemeEnabled, toggleContentItem, r.ToggleAfter)
	rep.check("results-window-cap", r.CapBelow == ui.MaxResultsWindows && r.CapRefused,
		"%d copies at the cap (control: all opened), after one more %d; status %q", r.CapBelow, r.CapCount, r.CapStatus)
	rep.check("results-window-theme", r.ThemeSame, "Midnight's JSON key colour reached the copy: %v", r.ThemeSame)
	rep.check("results-window-image", r.ImageCopy.Err == "" && r.ImageCopy.Enabled && r.ImageCopy.Got == r.ImageCopy.Want &&
		r.ImageCopy.Colors > 1 && strings.Contains(r.ImageNotice, "Copied") &&
		r.GraphCopy.Err == "" && r.GraphCopy.Got == r.GraphCopy.Want && r.GraphCopy.Colors > 1,
		"Copy as Image in a copy: chart button enabled %v, %v px (want %v), %d colours, notice %q %s; "+
			"graph %v px (want %v), %d colours %s",
		r.ImageCopy.Enabled, r.ImageCopy.Got, r.ImageCopy.Want, r.ImageCopy.Colors, r.ImageNotice, r.ImageCopy.Err,
		r.GraphCopy.Got, r.GraphCopy.Want, r.GraphCopy.Colors, r.GraphCopy.Err)

	var missing []string

	for _, it := range copyItems {
		key := it.title
		if it.json {
			key = "JSON " + key
		}

		if r.Copies[key] == "" {
			missing = append(missing, key)
		}
	}

	formatted := r.Copies[copyFormattedValue]
	rep.check("results-window-copies", len(r.Copies) == len(copyItems) && len(missing) == 0 && r.NoExport &&
		r.FormatSet && r.FormatReset && formatted == "100%",
		"every Copy item of the copy replaced the marker on the pasteboard; not: %q; no Export or Open in Excel %v; "+
			"order_id as %s %v (reset after %v), Copy Formatted Value %q, Copy as Image %q",
		missing, r.NoExport, copyFormat, r.FormatSet, r.FormatReset, formatted, r.Copies[copyTableImage])

	pk := r.Parked
	rep.check("results-window-parked", pk.Err == "" && pk.Parked && pk.OwnersParked == 2 && pk.Refocused &&
		pk.OwnersDropped == 1 && pk.CopyKeeps && pk.Held && pk.SpillKept && pk.RowsAfter > pk.RowsBefore,
		"P parked %v (owners %d); back in its query, the copy refocused %v; after DropParkedRuns owners %d, copy keeps P %v, "+
			"held %v, spill kept %v, rows %d → %d; %s",
		pk.Parked, pk.OwnersParked, pk.Refocused, pk.OwnersDropped, pk.CopyKeeps, pk.Held, pk.SpillKept, pk.RowsBefore, pk.RowsAfter, pk.Err)
	rep.check("results-window-parked-frees", pk.Closed && pk.SpillGone && pk.ClosedRun,
		"closing the copy: closed %v, P's spill file gone %v, P refused %v (control for results-window-parked)",
		pk.Closed, pk.SpillGone, pk.ClosedRun)
	resultsWindowMoreChecks(rep, r)
}

// resultsWindowMoreChecks reports the finished-runs rule and the main
// menu's binding.
func resultsWindowMoreChecks(rep *Report, r resultsWindowResult) {
	pk := r.Parked
	rep.check("results-window-parked-going", pk.RestoredGoing && !pk.GoingOpened && pk.FinishedItem && pk.FinishedOpened,
		"a run restored while running: going %v, opened %v (want false); once finished: menu item %v, opened %v",
		pk.RestoredGoing, pk.GoingOpened, pk.FinishedItem, pk.FinishedOpened)

	u := r.Unfinished
	rep.check("results-window-unfinished", u.Seen && u.Rows && !u.FetchingItem && !u.FetchingOpened &&
		u.State == "cancelled" && !u.CancelledItem && !u.CancelledOpen,
		"a run with rows, still fetching (seen %v): item %v, opened %v; stopped (%s, rows %v): item %v, opened %v %s",
		u.Seen, u.FetchingItem, u.FetchingOpened, u.State, u.Rows, u.CancelledItem, u.CancelledOpen, u.Err)

	rep.check("results-window-menu-binding", r.Binding.Err == "" && r.Binding.States["run"].is(false) && r.Binding.States["stop"].is(true),
		"after closing editor 2 (main went to %q) with a copy open, editor 1 runs: %+v %s",
		r.Binding.MainAfterClose, r.Binding.States, r.Binding.Err)
	rep.check("results-window-menu-binding-control", r.BindingControl.Err == "" &&
		r.BindingControl.States["run"].is(false) && r.BindingControl.States["stop"].is(true),
		"the same without a copy (main went to %q): %+v %s",
		r.BindingControl.MainAfterClose, r.BindingControl.States, r.BindingControl.Err)
	rep.check("results-window-closed", r.Left == 0, "%d results windows left", r.Left)
}

type resultsCyclesResult struct {
	Cycles                    int
	Owners                    int
	TargetsBefore             int
	TargetsAfter              int
	GoroutinesBefore          int
	GoroutinesAfter           int
	RegistriesBefore          []appkit.RegistryStat
	RegistriesAfter           []appkit.RegistryStat
	HeapBeforeMB, HeapAfterMB float64
	Collected                 bool
}

// resultsWindowCyclesFlow opens and closes a copy of one run
// resultsWindowCycles times, after a first cycle that warms caches.
func resultsWindowCyclesFlow(s *ui.Shell) resultsCyclesResult {
	var r resultsCyclesResult

	run := runQuery(s, copyQueryC)
	if run == nil {
		return r
	}

	cycle := func() *ui.ResultsWindow {
		var w *ui.ResultsWindow

		onMain(func() { w = s.OpenResultsWindow(ui.TabResults) })

		if w == nil || !closeResultsWindow(w) {
			return nil
		}

		return w
	}

	if cycle() == nil {
		return r
	}

	time.Sleep(time.Second)
	onMain(func() {
		r.TargetsBefore = objc.TargetCount()
		r.RegistriesBefore = appkit.RegistryStats()
	})

	r.GoroutinesBefore = runtime.NumGoroutine()
	r.HeapBeforeMB = liveHeapMB()

	var last weak.Pointer[ui.ResultsWindow]

	for range resultsWindowCycles {
		w := cycle()
		if w == nil {
			return r
		}

		last = weak.Make(w)
		r.Cycles++
	}

	time.Sleep(time.Second)

	for deadline := time.Now().Add(windowSettleTimeout); last.Value() != nil && time.Now().Before(deadline); {
		runtime.GC()
		onMain(func() {})
		time.Sleep(100 * time.Millisecond)
	}

	r.Collected = last.Value() == nil
	r.GoroutinesAfter = runtime.NumGoroutine()
	r.HeapAfterMB = liveHeapMB()

	onMain(func() {
		r.TargetsAfter = objc.TargetCount()
		r.RegistriesAfter = appkit.RegistryStats()
		r.Owners = run.Owners()
	})

	return r
}

func resultsWindowCyclesChecks(rep *Report, r resultsCyclesResult) {
	grown := grownRegistries(windowsResult{RegistriesBefore: r.RegistriesBefore, RegistriesAfter: r.RegistriesAfter})
	rep.check("results-window-cycles", r.Cycles == resultsWindowCycles && r.Owners == 1 && r.Collected &&
		r.GoroutinesAfter <= r.GoroutinesBefore+windowGoroutineSlack && len(grown) == 0 &&
		r.TargetsAfter <= r.TargetsBefore+menuTargetSlack,
		"%d cycles; owners %d; last window collected %v; goroutines %d → %d; targets %d → %d; heap %.1f → %.1f MB; grown registries %v",
		r.Cycles, r.Owners, r.Collected, r.GoroutinesBefore, r.GoroutinesAfter, r.TargetsBefore, r.TargetsAfter,
		r.HeapBeforeMB, r.HeapAfterMB, grown)
}
