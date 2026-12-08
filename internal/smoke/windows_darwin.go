//go:build darwin

package smoke

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
	"github.com/paulourio/bqui/internal/webkit"
)

// windowCycles is how many times windowsFlow opens and closes a window.
const windowCycles = 20

type windowsResult struct {
	Opened, Windows        int
	SameWorkbook           bool
	OwnTab                 bool
	BothRan                bool
	RunsDiffer             bool
	StatementPerWindow     bool
	ResultsWindowKeepsMain bool
	StatementDiag          string
	BothThemed             bool
	Closed                 bool
	WindowsAfter           int
	Sync                   windowsSyncResult
	// Whether every closed window was freed at three points: the start
	// (after the keys phase's ⇧⌘N window), after the window that ran a
	// query closed, and after the sync flow's windows closed.
	FreedAtStart, FreedAfterRun, FreedAfterSync bool

	// Before and after the open/close cycles.
	Cycles                    int
	GoroutinesBefore          int
	GoroutinesAfter           int
	WebBefore, WebAfter       webkit.OwnerCounts
	TargetsBefore             int
	TargetsAfter              int
	RegistriesBefore          []appkit.RegistryStat
	RegistriesAfter           []appkit.RegistryStat
	HeapBeforeMB, HeapAfterMB float64
	FootBeforeKB, FootAfterKB int64
	StoresBefore, StoresAfter int
	SettledBefore             bool // every closed window was freed before the counts
	SettledAfter              bool
	// AppKit's windows when a settle wait timed out (diagnostics).
	Lingering []string
	Shells    int // empty closed windows AppKit still keeps

	// CommandsBefore and CommandsAfter count live command targets by
	// where they were made, around the cycles; MenuCommands is how many
	// one main menu holds (AppKit may keep a few past main menus).
	CommandsBefore, CommandsAfter map[string]int
	MenuCommands                  int
}

// openWindow opens a window from s (⇧⌘N) and waits for its editor.
func openWindow(s *ui.Shell) *ui.Shell {
	var w *ui.Shell

	onMain(func() { w = s.NewWindow() })

	if w == nil || !w.Editor.WaitReady(editorReadyTimeout) {
		return nil
	}

	return w
}

// closeWindow closes w as its close button would and waits for Close.
func closeWindow(w *ui.Shell) bool {
	onMain(func() { objc.Msg(w.Window, "performClose:", objc.Nil) })

	return waitMain(loadTimeout, w.Closed)
}

func liveHeapMB() float64 {
	runtime.GC()

	var m runtime.MemStats

	runtime.ReadMemStats(&m)

	return float64(m.HeapAlloc) / (1 << 20)
}

// windowsFlow opens a second window and checks what it shares and what it
// keeps apart, closes it, then opens and closes a window windowCycles
// times and records what is left.
func windowsFlow(s *ui.Shell) windowsResult {
	var r windowsResult

	r.FreedAtStart = waitMain(windowSettleTimeout, func() bool { return windowsFreed(s) })

	w := openWindow(s)
	if w == nil {
		return r
	}

	r.Opened = 1

	onMain(func() {
		r.Windows = len(s.Windows())
		q1, _ := s.Workspace.CurrentQuery()
		q2, _ := w.Workspace.CurrentQuery()
		r.SameWorkbook = q1.Workbook == q2.Workbook && q1.Path != q2.Path
		r.OwnTab = w.Workspace.Tab().ID == w.WindowID() && w.WindowID() != s.WindowID()
	})

	// Both windows run at once; each shows its own run.
	var r1, r2 *app.Run

	onMain(func() {
		s.RunSQL("SELECT order_id FROM orders LIMIT 10")
		w.RunSQL("SELECT customer FROM orders LIMIT 20")
		r1, r2 = s.Results.Current(), w.Results.Current()
	})

	if r1 != nil && r2 != nil {
		for _, run := range []*app.Run{r1, r2} {
			select {
			case <-run.Done():
			case <-time.After(loadTimeout):
			}
		}

		r.BothRan = r1.Snapshot().State == app.RunDone && r2.Snapshot().State == app.RunDone
		r.RunsDiffer = r1 != r2 && r1.Snapshot().TotalRows != r2.Snapshot().TotalRows
	}

	r.StatementPerWindow, r.ResultsWindowKeepsMain, r.StatementDiag = checkStatementPanePerWindow(s, w)

	// A theme change reaches both editors.
	var before string

	onMain(func() { before = s.Theme.Name; s.ApplyTheme("Midnight") })
	r.BothThemed = waitMain(loadTimeout, func() bool {
		return s.Editor.AppliedTheme() == "bqui-dark" && w.Editor.AppliedTheme() == "bqui-dark"
	})
	onMain(func() { s.ApplyTheme(before) })

	r.Sync = windowsSyncFlow(s, w)
	r.FreedAfterSync = waitMain(windowSettleTimeout, func() bool { return len(s.Windows()) == 2 && windowsFreed(s) })
	r.Closed = closeWindow(w)
	r.FreedAfterRun = waitMain(windowSettleTimeout, func() bool { return windowsFreed(s) })

	onMain(func() { r.WindowsAfter = len(s.Windows()) })

	windowCyclesFlow(s, &r)

	return r
}

// windowCyclesFlow opens and closes a window windowCycles times. A first
// cycle warms caches and lazily built classes before the counts start.
func windowCyclesFlow(s *ui.Shell, r *windowsResult) {
	if w := openWindow(s); w == nil || !closeWindow(w) {
		return
	}

	time.Sleep(time.Second) // WebKit ends the page's process asynchronously
	r.SettledBefore = waitMain(windowSettleTimeout, func() bool { return windowsFreed(s) })

	onMain(func() {
		r.TargetsBefore = objc.TargetCount()
		r.WebBefore = webkit.Owners()
		r.RegistriesBefore = appkit.RegistryStats()
		r.CommandsBefore = appkit.CommandSites()
		r.StoresBefore = s.CatalogStores()
	})

	r.GoroutinesBefore = runtime.NumGoroutine()
	r.HeapBeforeMB = liveHeapMB()
	r.FootBeforeKB = footprintKB(os.Getpid())

	for range windowCycles {
		w := openWindow(s)
		if w == nil || !closeWindow(w) {
			return
		}

		r.Cycles++
	}

	r.SettledAfter = waitMain(windowSettleTimeout, func() bool { return windowsFreed(s) })

	onMain(func() { r.Shells = lingeringShells(s) })

	if !r.SettledBefore || !r.SettledAfter {
		onMain(func() { r.Lingering = appWindows(s) })
	}

	r.GoroutinesAfter = runtime.NumGoroutine()
	r.HeapAfterMB = liveHeapMB()
	r.FootAfterKB = footprintKB(os.Getpid())

	onMain(func() {
		r.TargetsAfter = objc.TargetCount()
		r.WebAfter = webkit.Owners()
		r.RegistriesAfter = appkit.RegistryStats()
		r.CommandsAfter = appkit.CommandSites()
		r.MenuCommands = appkit.MenuCommands(objc.Msg(s.NSApp, "mainMenu"))
		r.StoresAfter = s.CatalogStores()
	})
}

func windowsChecks(rep *Report, r windowsResult) {
	rep.check("windows-open", r.Opened == 1 && r.Windows == 2 && r.SameWorkbook && r.OwnTab,
		"opened %d, %d windows, new query in the same workbook %v, own tab %v", r.Opened, r.Windows, r.SameWorkbook, r.OwnTab)
	rep.check("windows-run-both", r.BothRan && r.RunsDiffer, "both windows ran %v, separate results %v", r.BothRan, r.RunsDiffer)
	rep.check("windows-statement-pane", r.StatementPerWindow && r.ResultsWindowKeepsMain,
		"per-window statement pane %v, ResultsWindow isolated %v (%s)", r.StatementPerWindow, r.ResultsWindowKeepsMain, r.StatementDiag)
	rep.check("windows-theme-both", r.BothThemed, "Midnight reached both editors: %v", r.BothThemed)
	rep.check("windows-close", r.Closed && r.WindowsAfter == 1 && r.FreedAtStart && r.FreedAfterSync && r.FreedAfterRun,
		"closed %v, %d windows left; closed windows freed at the start %v, after the sync windows %v, after the run window %v",
		r.Closed, r.WindowsAfter, r.FreedAtStart, r.FreedAfterSync, r.FreedAfterRun)
	windowsSyncChecks(rep, r.Sync)
	rep.check("windows-cycles", r.Cycles == windowCycles && r.SettledBefore && r.SettledAfter && r.WebAfter == r.WebBefore &&
		r.GoroutinesAfter <= r.GoroutinesBefore+windowGoroutineSlack &&
		len(grownRegistries(r)) == 0 &&
		r.StoresAfter <= r.StoresBefore && r.Shells <= maxLingeringShells,
		"%d cycles (closed windows freed before %v, after %v); web handlers %v → %v; goroutines %d → %d; targets %d → %d; heap %.1f → %.1f MB; "+
			"footprint %d → %d KB; catalog stores %d → %d; empty windows AppKit keeps %d; AppKit windows %q; "+
			"grown registries %v; grown command sites %v; registries %+v",
		r.Cycles, r.SettledBefore, r.SettledAfter, r.WebBefore, r.WebAfter, r.GoroutinesBefore, r.GoroutinesAfter,
		r.TargetsBefore, r.TargetsAfter, r.HeapBeforeMB, r.HeapAfterMB,
		r.FootBeforeKB, r.FootAfterKB, r.StoresBefore, r.StoresAfter, r.Shells, r.Lingering, grownRegistries(r),
		grownSites(r.CommandsBefore, r.CommandsAfter), r.RegistriesAfter)
}

// grownSites lists the sites with more live command targets after than
// before, sorted.
func grownSites(before, after map[string]int) []string {
	var grown []string

	for site, n := range after {
		if n > before[site] {
			grown = append(grown, fmt.Sprintf("%s %d→%d", site, before[site], n))
		}
	}

	slices.Sort(grown)

	return grown
}

// grownRegistries names the registries with more live entries after the
// cycles than before: each closed window's views, controllers and their
// Go state must go with it.
func grownRegistries(r windowsResult) []string {
	before := make(map[string]int, len(r.RegistriesBefore))
	for _, st := range r.RegistriesBefore {
		before[st.Name] = st.Live
	}

	var grown []string

	for _, st := range r.RegistriesAfter {
		if st.Live > before[st.Name]+registrySlack(st.Name, r.Shells, r.MenuCommands) {
			grown = append(grown, fmt.Sprintf("%s %d→%d", st.Name, before[st.Name], st.Live))
		}
	}

	return grown
}

// windowsFreed reports whether every closed window's content is gone: each
// window's toolbar state lives exactly as long as its toolbar, which Close
// detaches with the views. Main thread.
func windowsFreed(s *ui.Shell) bool {
	return liveEntries("toolbars") == len(s.Windows())
}

// lingeringShells counts closed windows whose (empty) window object AppKit
// still keeps: each window's delegate and key handler live as long as the
// window object. Main thread.
func lingeringShells(s *ui.Shell) int {
	return liveEntries("windowDelegates") - len(s.Windows())
}

func liveEntries(name string) int {
	for _, st := range appkit.RegistryStats() {
		if st.Name == name {
			return st.Live
		}
	}

	return -1
}

// registrySlack is the growth registry name may show over the cycles,
// given the empty closed windows AppKit still keeps (shells). The window
// delegates and key handlers follow the window object, not its content:
// they vary with those windows, whose number is bounded separately
// (maxLingeringShells). Targets and commands vary by one main menu per
// kept window, and by one even when none is kept (menuTargetSlack;
// commands: menuCommands, the count of one main menu, plus
// menuCommandSlack). Every other registry must come back to its count.
func registrySlack(name string, shells, menuCommands int) int {
	// One past main menu AppKit keeps anyway, and one per kept window: on
	// macOS 26 a run that kept one empty window kept two menus (commands
	// 160 → 240), and 80 cycles keep no more than 20 do.
	menus := shells + 1

	switch name {
	case "windowDelegates", "keyHandlers":
		return maxLingeringShells
	case "targets":
		return menus * menuTargetSlack
	case "commands":
		return menus*menuCommands + menuCommandSlack
	}

	return 0
}

// maxLingeringShells is how many empty closed windows AppKit may keep: in
// the VM it keeps at most one, after windows close in quick succession,
// and lets it go later.
const maxLingeringShells = 2

// appWindows describes the windows AppKit still lists: title, visible,
// whether bqui still has it open, and its retain count. Main thread.
func appWindows(s *ui.Shell) []string {
	open := map[objc.ID]bool{}
	for _, w := range s.Windows() {
		open[w.Window] = true
	}

	var out []string

	for _, w := range objc.ArrayItems(objc.Msg(s.NSApp, "windows")) {
		out = append(out, fmt.Sprintf("%s visible=%v open=%v rc=%d",
			objc.GoString(objc.Msg(w, "title")), objc.Send[bool](w, "isVisible"), open[w],
			objc.Send[uint64](w, "retainCount")))
	}

	return out
}

// windowSettleTimeout bounds the wait for closed windows to go.
const windowSettleTimeout = 10 * time.Second

// The main menu is rebuilt for each window that becomes main, and AppKit
// keeps the menu it replaced for a while, so either count may include one
// extra main menu: about 40 targets, and about 40 commands (the items with
// an Enabled func; 19 in 2026-11, so the check counts them: menuCommands).
// macOS 26 kept one more past main menu after the cycles than before
// them (commands 120 → 160 from RebuildMenus, 2026-12-04). Each empty
// closed window AppKit still keeps holds one more such menu: runs that
// end with two kept windows show about 80 targets. A window that leaks
// three targets or one command shows over the slack after the 20 cycles
// (60 targets, or 20 commands against menuCommandSlack's 10, on top of
// the kept menus); the view registries, which have no slack, catch a
// leaked view tree.
const (
	menuTargetSlack  = 50
	menuCommandSlack = 10
)

// windowGoroutineSlack allows for goroutines that come and go on their own
// (timers, the watchdog) between the two counts.
const windowGoroutineSlack = 5

// checkStatementPanePerWindow verifies that resizing and folding the
// Exec Graph statement pane in w leaves s's width and fold state
// untouched, and that resizing/folding in a ResultsWindow leaves both
// main windows' persisted states untouched.
func checkStatementPanePerWindow(s, w *ui.Shell) (perWindow, rwIsolated bool, diag string) {
	onMain(func() {
		s.SelectTab(ui.TabGraph)
		w.SelectTab(ui.TabGraph)
		layoutWindow(s.Window)
		layoutWindow(w.Window)
	})

	if !waitMain(loadTimeout, func() bool { return s.GraphTab.Restored() && w.GraphTab.Restored() }) {
		onMain(func() {
			diag = fmt.Sprintf("restored timeout: s=%v w=%v", s.GraphTab.Restored(), w.GraphTab.Restored())
		})

		return false, false, diag
	}

	const testWidth = 220.0

	var (
		sWidth0, sPersisted0, wWidth0, wWidth1 float64
		sFold0, sPersistedFold0                bool
	)

	onMain(func() {
		sWidth0, sFold0 = s.GraphTab.StatementWidth(), s.GraphTab.Folded()
		sPersisted0, sPersistedFold0 = s.Layout().StatementPane()
		wWidth0 = w.GraphTab.StatementWidth()
		w.GraphTab.SetStatementWidth(testWidth)
		layoutWindow(w.Window)
		wWidth1 = w.GraphTab.StatementWidth()
	})

	onMain(func() {
		objc.Msg(w.Statement.Fold, "performClick:", objc.Nil)
		layoutWindow(w.Window)
		layoutWindow(s.Window)
	})

	onMain(func() {
		sw, sf := s.Layout().StatementPane()
		ww, wf := w.Layout().StatementPane()
		resized := math.Abs(wWidth0-app.StatementWidth) < 2 &&
			math.Abs(wWidth1-testWidth) < 2
		perWindow = resized && w.GraphTab.Folded() &&
			math.Abs(ww-wWidth1) < 2 && wf &&
			math.Abs(s.GraphTab.StatementWidth()-sWidth0) < 2 &&
			s.GraphTab.Folded() == sFold0 &&
			math.Abs(sw-sPersisted0) < 2 && sf == sPersistedFold0
		diag = fmt.Sprintf("w0=%.1f w1=%.1f wFold=%v wPersisted=(%.1f,%v) s0=(%.1f,%v) sNow=(%.1f,%v) sPersisted0=(%.1f,%v) sPersisted=(%.1f,%v)",
			wWidth0, wWidth1, w.GraphTab.Folded(), ww, wf, sWidth0, sFold0, s.GraphTab.StatementWidth(), s.GraphTab.Folded(), sPersisted0, sPersistedFold0, sw, sf)
	})

	var rw *ui.ResultsWindow

	onMain(func() { rw = s.OpenResultsWindow(ui.TabGraph) })
	if rw != nil {
		onMain(func() { layoutWindow(rw.Window) })

		if waitMain(loadTimeout, rw.GraphTabRestored) {
			onMain(func() {
				rw.SetStatementWidth(240)
				layoutWindow(rw.Window)
			})
			onMain(func() {
				objc.Msg(rw.Statement().Fold, "performClick:", objc.Nil)
				layoutWindow(rw.Window)
				sw2, sf2 := s.Layout().StatementPane()
				ww2, wf2 := w.Layout().StatementPane()
				rwIsolated = rw.StatementFolded() &&
					math.Abs(ww2-wWidth1) < 2 && wf2 &&
					math.Abs(sw2-sPersisted0) < 2 && sf2 == sPersistedFold0
				diag += fmt.Sprintf("; rwFold=%v wAfterRW=(%.1f,%v) sAfterRW=(%.1f,%v)", rw.StatementFolded(), ww2, wf2, sw2, sf2)
			})
		} else {
			diag += "; rw restore timeout"
		}

		onMain(func() { objc.Msg(rw.Window, "performClose:", objc.Nil) })
		waitMain(loadTimeout, rw.Closed)
	} else {
		diag += "; rw nil"
	}

	onMain(func() {
		s.SelectTab(ui.TabResults)
		w.SelectTab(ui.TabResults)
	})

	return perWindow, rwIsolated, diag
}
