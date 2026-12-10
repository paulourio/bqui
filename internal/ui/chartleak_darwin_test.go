//go:build darwin

package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/chartdata"
	"github.com/paulourio/bqui/internal/objc"
)

// A Chart pane in a closed window frees every target it made: its
// pickers', its button's and its canvas's (the windows smoke check counts
// them over 20 window cycles).
func TestChartPaneFreesItsTargets(t *testing.T) {
	cycle := func() {
		onMain(t, func() {
			objc.WithPool(func() {
				win := appkit.NewWindow("chart-leak", appkit.MakeRect(0, 0, 800, 500))
				p := newChartPane(chartHost{})
				appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)
				p.sync()
				p.Close()
				objc.Msg(win, "close")
				objc.Release(win)
			})
		})
		time.Sleep(50 * time.Millisecond)
	}

	cycle() // warm up lazily built classes and caches

	var before, after int

	onMain(t, func() { before = objc.TargetCount() })

	for range 10 {
		cycle()
	}

	onMain(t, func() { after = objc.TargetCount() })

	if after > before {
		t.Fatalf("targets %d → %d over 10 panes", before, after)
	}
}

// Windows that open and close leave no targets behind (with the Chart
// pane in each).
func TestWindowCyclesFreeTargets(t *testing.T) {
	s := newChartShell(t)

	// The main window shows a job's results, as after History's Show
	// Results, so new windows start from a layout with results.
	onMain(t, func() { s.RunSQL("SELECT order_id, total FROM orders LIMIT 50") })
	waitChart(t, "the run", func() bool {
		snap, ok := s.Results.Snapshot()
		return ok && snap.Job != nil && snap.State == app.RunDone
	})
	onMain(t, func() { snap, _ := s.Results.Snapshot(); s.ShowRun(s.Runner.OpenJob(*snap.Job)) })
	time.Sleep(time.Second)

	cycle := func() {
		var w *Shell

		onMain(t, func() { w = s.NewWindow() })

		if w == nil || !w.Editor.WaitReady(20*time.Second) {
			t.Fatal("no window")
		}

		onMain(t, func() { objc.Msg(w.Window, "performClose:", objc.Nil) })
		waitChart(t, "the close", w.Closed)
		time.Sleep(200 * time.Millisecond)
	}

	cycle()

	var (
		before, after           int
		sitesBefore, sitesAfter map[string]int
	)

	onMain(t, func() { before, sitesBefore = objc.TargetCount(), objc.TargetSites() })

	for range 6 {
		cycle()
	}

	time.Sleep(time.Second)
	onMain(t, func() { after, sitesAfter = objc.TargetCount(), objc.TargetSites() })
	t.Logf("targets %d → %d over 6 windows; grown sites %v", before, after, grownSites(sitesBefore, sitesAfter))

	if after > before+40 {
		t.Fatalf("targets %d → %d over 6 windows", before, after)
	}
}

// Windows that open and close after the main window charted a library
// query's result with stored picks, and reopened that job: no targets
// stay behind beyond the main menu's slack.
func TestWindowCyclesWithPicksFreeTargets(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT order_id, created_at, customer, total FROM orders LIMIT 50")

	onMain(t, func() {
		s.SelectTab(TabChart)
		s.RunSQL(s.Workspace.Tab().SQL)
	})
	waitChart(t, "the chart", func() bool { c, _ := s.Chart.Built(); return c != nil && s.Chart.Settled() })
	onMain(t, func() {
		s.Chart.SetPicks(chartdata.Picks{Kind: chartdata.Bar, X: "customer.name", Y: []string{"total"}})
	})
	waitChart(t, "the bar chart", func() bool { c, _ := s.Chart.Built(); return c != nil && c.Kind == chartdata.Bar && s.Chart.Settled() })
	time.Sleep(time.Second) // the run is recorded
	onMain(t, func() { snap, _ := s.Results.Snapshot(); s.ShowRun(s.Runner.OpenJob(*snap.Job)) })
	waitChart(t, "the job's picks", func() bool { return s.Chart.Picks() != nil && s.Chart.Settled() })

	cycle := func() {
		var w *Shell

		onMain(t, func() { w = s.NewWindow() })

		if w == nil || !w.Editor.WaitReady(20*time.Second) {
			t.Fatal("no window")
		}

		time.Sleep(300 * time.Millisecond)
		onMain(t, func() { objc.Msg(w.Window, "performClose:", objc.Nil) })
		waitChart(t, "the close", w.Closed)
		time.Sleep(200 * time.Millisecond)
	}

	cycle()

	var before, after int

	onMain(t, func() { before = objc.TargetCount() })

	for range 6 {
		cycle()
	}

	time.Sleep(time.Second)
	onMain(t, func() { after = objc.TargetCount() })
	t.Logf("targets %d → %d over 6 windows", before, after)

	if after > before+40 {
		t.Fatalf("targets %d → %d over 6 windows", before, after)
	}
}

// Clear and Close must drop the cached chartLayout (which points to
// *chartdata.Chart) as well as the run snapshot so cleared or closed panes
// cannot pin chart series memory.
func TestChartPaneClearAndCloseDropLayoutAndRun(t *testing.T) {
	onMain(t, func() {
		p := newChartPane(chartHost{})
		c := &chartdata.Chart{}
		p.shown = c
		p.layout = chartLayout{ok: true, chart: c}
		p.run = &app.Run{}

		p.Clear()

		if p.shown != nil || p.layout.chart != nil || p.run != nil {
			t.Fatalf("after Clear: shown=%v layout.chart=%v run=%v, want all nil", p.shown, p.layout.chart, p.run)
		}

		p.shown = c
		p.layout = chartLayout{ok: true, chart: c}
		p.run = &app.Run{}

		p.Close()

		if p.shown != nil || p.layout.chart != nil || p.run != nil {
			t.Fatalf("after Close: shown=%v layout.chart=%v run=%v, want all nil", p.shown, p.layout.chart, p.run)
		}
	})
}

// grownSites lists the sites whose count grew from before to after, as
// "site +n", largest growth first.
func grownSites(before, after map[string]int) []string {
	type growth struct {
		site string
		n    int
	}

	var grown []growth

	for site, n := range after {
		if d := n - before[site]; d > 0 {
			grown = append(grown, growth{site, d})
		}
	}

	slices.SortFunc(grown, func(a, b growth) int { return cmp.Or(b.n-a.n, strings.Compare(a.site, b.site)) })

	out := make([]string, len(grown))
	for i, g := range grown {
		out[i] = fmt.Sprintf("%s +%d", g.site, g.n)
	}

	return out
}
