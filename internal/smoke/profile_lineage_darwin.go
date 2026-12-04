//go:build darwin

package smoke

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
	"github.com/paulourio/bqui/internal/workload"
)

// Lineage profile sizes (docs/lineage.md, budgets in the chain C plan).
const (
	lineageLStatements = 40 // the L case: 40 statements of 10 CTEs
	lineageLCTEs       = 10
	lineageDraws       = 20   // frames drawn per case, median reported
	lineageHitTests    = 1000 // hit tests per case, in one main-thread turn
	lineageEdits       = 5    // edits timed per case
	lineageIdleWait    = 2 * time.Second
)

// lineageL is the L script: each statement a temp table of chained CTEs.
func lineageL() string {
	var b strings.Builder

	for i := range lineageLStatements {
		fmt.Fprintf(&b, "CREATE TEMP TABLE t%d AS\nWITH ", i)

		for c := range lineageLCTEs {
			src := fmt.Sprintf("p.d.src_%d", i)
			if c > 0 {
				src = fmt.Sprintf("c%d", c-1)
			}

			if c > 0 {
				b.WriteString(",\n")
			}

			fmt.Fprintf(&b, "c%d AS (SELECT id FROM %s JOIN p.dim.d%d USING (id))", c, src, c)
		}

		fmt.Fprintf(&b, "\nSELECT id FROM c%d;\n", lineageLCTEs-1)
	}

	return b.String()
}

// lineagePhase times the Lineage tab on the typical workload and on the
// L script: edit → applied graph, drawing a frame at 1× and at 0.2×,
// hit tests, and the main thread's apply; then checks that a hidden tab
// and a switched-off lineage parse nothing.
func lineagePhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	typical, _, _ := workload.Typical()

	var ops []time.Duration

	for _, c := range []struct{ name, sql string }{{"typical", typical}, {"l", lineageL()}} {
		ops = append(ops, lineageCase(s, ph, c.name, c.sql)...)
	}

	lineageHidden(s, ph)

	return ops, "edit → lineage applied (typical and L); draws, hit tests and apply in timings"
}

// lineageCase loads sql, shows the tab and times it.
func lineageCase(s *ui.Shell, ph *phaseRun, name, sql string) []time.Duration {
	setTextAndWait(s, ph, func() { s.Editor.SetText(sql) })
	onMain(func() { s.ShowBottomTab(ui.TabLineage) })

	if !waitMain(loadTimeout, func() bool { return s.Lineage().Layout() != nil }) {
		ph.fail("%s: no lineage graph", name)

		return nil
	}

	ops := make([]time.Duration, 0, lineageEdits)

	for i := range lineageEdits {
		var applies int

		onMain(func() {
			applies = s.LineageStats().Applies
			s.Editor.AppendText(fmt.Sprintf("-- edit %d\n", i))
		})

		t0 := time.Now()
		if !waitMain(loadTimeout, func() bool { return s.LineageStats().Applies > applies }) {
			ph.fail("%s: edit %d applied no graph", name, i)

			break
		}

		ops = append(ops, time.Since(t0))
	}

	var nodes, routes int

	onMain(func() {
		p := s.Lineage()
		nodes, routes = p.Scene().Len(), len(p.Layout().Routes)
	})

	if nodes == 0 {
		ph.fail("%s: an empty graph", name)
	}

	ph.count(name+"_nodes", int64(nodes))
	ph.count(name+"_routes", int64(routes))
	ph.timing(name+"_draw_1x", medianDraw(s, 1))
	ph.timing(name+"_draw_0.2x", medianDraw(s, 0.2))
	ph.timing(name+"_clicks_1000", clickProbe(s))
	ph.timing(name+"_apply_max", s.LineageStats().MaxApply)
	ph.timing(name+"_relayout", s.LineageStats().Relayout)

	return ops
}

// medianDraw draws the canvas lineageDraws times at magnification mag and
// returns the median.
func medianDraw(s *ui.Shell, mag float64) time.Duration {
	p := s.Lineage()
	onMain(func() { objc.Msg(p.Scroll, "setMagnification:", mag) })

	ds := make([]time.Duration, 0, lineageDraws)
	for range lineageDraws {
		ds = append(ds, timedMain(s, func() {
			objc.Msg(p.Canvas, "setNeedsDisplay:", true)
			objc.Msg(p.Canvas, "displayIfNeeded")
		}))
	}

	onMain(func() { objc.Msg(p.Scroll, "setMagnification:", 1.0) })
	slices.Sort(ds)

	return ds[len(ds)/2]
}

// clickProbe maps lineageHitTests points spread over the graph to actions
// in one main-thread turn (hit test only: stale, so nothing moves).
func clickProbe(s *ui.Shell) time.Duration {
	var d time.Duration

	onMain(func() {
		p := s.Lineage()
		sc, lay := p.Scene(), p.Layout()
		m := lineageview.FixedMetrics(1)
		g := lineageview.GeomAt(1)
		t0 := time.Now()

		for i := range lineageHitTests {
			pt := dag.Point{X: lay.Width * float64(i%37) / 37, Y: lay.Height * float64(i%23) / 23}
			lineageview.Click(sc, lay, pt, 1, true, g, m)
		}

		d = time.Since(t0)
	})

	return d
}

// lineageHidden edits with the tab hidden: no build may start.
func lineageHidden(s *ui.Shell, ph *phaseRun) {
	var runs, parsed int64

	onMain(func() {
		s.SelectTab(ui.TabResults)
		runs, parsed = s.LineagePipeline().Runs(), s.LineagePipeline().Parsed()
		s.Editor.AppendText("-- hidden edit\n")
	})

	time.Sleep(lineageIdleWait)

	onMain(func() {
		dr, dp := s.LineagePipeline().Runs()-runs, s.LineagePipeline().Parsed()-parsed
		ph.count("hidden_runs", dr)
		ph.count("hidden_parsed", dp)

		if dr != 0 || dp != 0 || s.Lineage().Scene() != nil {
			ph.fail("hidden tab: %d builds, %d statements parsed, scene kept %v", dr, dp, s.Lineage().Scene() != nil)
		}
	})
}
