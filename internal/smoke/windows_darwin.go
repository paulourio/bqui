//go:build darwin

package smoke

import (
	"fmt"
	"os"
	"runtime"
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
	Opened, Windows int
	SameWorkbook    bool
	OwnTab          bool
	BothRan         bool
	RunsDiffer      bool
	BothThemed      bool
	Closed          bool
	WindowsAfter    int

	// Before and after the open/close cycles.
	Cycles                    int
	GoroutinesBefore          int
	GoroutinesAfter           int
	WebBefore, WebAfter       [2]int
	TargetsBefore             int
	TargetsAfter              int
	RegistriesBefore          []appkit.RegistryStat
	RegistriesAfter           []appkit.RegistryStat
	HeapBeforeMB, HeapAfterMB float64
	FootBeforeKB, FootAfterKB int64
}

// openWindow opens a window from s (⌘N) and waits for its editor.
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

	// A theme change reaches both editors.
	var before string

	onMain(func() { before = s.Theme.Name; s.ApplyTheme("Midnight") })
	r.BothThemed = waitMain(loadTimeout, func() bool {
		return s.Editor.AppliedTheme() == "bqui-dark" && w.Editor.AppliedTheme() == "bqui-dark"
	})
	onMain(func() { s.ApplyTheme(before) })

	r.Closed = closeWindow(w)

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

	onMain(func() {
		r.TargetsBefore = objc.TargetCount()
		r.WebBefore[0], r.WebBefore[1] = webkit.Owners()
		r.RegistriesBefore = appkit.RegistryStats()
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

	time.Sleep(time.Second)

	r.GoroutinesAfter = runtime.NumGoroutine()
	r.HeapAfterMB = liveHeapMB()
	r.FootAfterKB = footprintKB(os.Getpid())

	onMain(func() {
		r.TargetsAfter = objc.TargetCount()
		r.WebAfter[0], r.WebAfter[1] = webkit.Owners()
		r.RegistriesAfter = appkit.RegistryStats()
	})
}

func windowsChecks(rep *Report, r windowsResult) {
	rep.check("windows-open", r.Opened == 1 && r.Windows == 2 && r.SameWorkbook && r.OwnTab,
		"opened %d, %d windows, new query in the same workbook %v, own tab %v", r.Opened, r.Windows, r.SameWorkbook, r.OwnTab)
	rep.check("windows-run-both", r.BothRan && r.RunsDiffer, "both windows ran %v, separate results %v", r.BothRan, r.RunsDiffer)
	rep.check("windows-theme-both", r.BothThemed, "Midnight reached both editors: %v", r.BothThemed)
	rep.check("windows-close", r.Closed && r.WindowsAfter == 1, "closed %v, %d windows left", r.Closed, r.WindowsAfter)
	rep.check("windows-cycles", r.Cycles == windowCycles && r.WebAfter == r.WebBefore &&
		r.GoroutinesAfter <= r.GoroutinesBefore+windowGoroutineSlack &&
		r.TargetsAfter <= r.TargetsBefore+windowTargetSlack && len(grownRegistries(r)) == 0,
		"%d cycles; web handlers %v → %v; goroutines %d → %d; targets %d → %d; heap %.1f → %.1f MB; "+
			"footprint %d → %d KB; grown registries %v; registries %+v",
		r.Cycles, r.WebBefore, r.WebAfter, r.GoroutinesBefore, r.GoroutinesAfter,
		r.TargetsBefore, r.TargetsAfter, r.HeapBeforeMB, r.HeapAfterMB,
		r.FootBeforeKB, r.FootAfterKB, grownRegistries(r), r.RegistriesAfter)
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
		if st.Live > before[st.Name] {
			grown = append(grown, fmt.Sprintf("%s %d→%d", st.Name, before[st.Name], st.Live))
		}
	}

	return grown
}

// windowTargetSlack allows for targets of app-wide controls rebuilt while
// windows come and go (the main menu is rebuilt for the main window).
const windowTargetSlack = 10

// windowGoroutineSlack allows for goroutines that come and go on their own
// (timers, the watchdog) between the two counts.
const windowGoroutineSlack = 5
