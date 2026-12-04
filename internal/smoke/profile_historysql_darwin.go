//go:build darwin

package smoke

import (
	"fmt"
	"slices"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// historySQLSizes are the SQL lengths of the jobs the history-sql phase
// lists, up to BigQuery's 1 MB query limit.
var historySQLSizes = []int{4 << 10, 64 << 10, 256 << 10, 1 << 20}

// historySQLTrials is how many times each operation is timed per job.
const historySQLTrials = 3

// historySQLUser is the fake backend's user: My jobs lists only its jobs.
const historySQLUser = "you@example.com"

// historySQLPhase lists jobs with longer and longer SQL in History's My
// jobs and times, on the main thread with drawing, what a right-click on
// a row does (select it) and what any redraw does (bug 02: a pipeline
// job froze the UI for 1 to 10 s on right-click).
func historySQLPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	adder, ok := s.JobsBackend().(interface{ AddJob(*bigquery.Job) })
	if !ok {
		ph.fail("the jobs backend cannot add jobs")

		return nil, ""
	}

	ids := make([]string, len(historySQLSizes))

	for i, n := range historySQLSizes {
		ids[i] = fmt.Sprintf("%s-%012d", jobDetailsPipelineID, n)
		j := jobDetailsJob(ids[i], jobDetailsSQL(n, true, false), 3)
		j.UserEmail = historySQLUser
		adder.AddJob(j)
	}

	onMain(func() {
		s.SelectTab(ui.TabHistory)
		s.History.SetScope(ui.HistoryScopeMine)
		s.History.Reload()
	})

	if !waitMain(loadTimeout, func() bool { return historySQLRow(s, ids[len(ids)-1]) >= 0 }) {
		ph.fail("the jobs did not reach History")

		return nil, ""
	}

	var (
		ops   []time.Duration
		notes []string
	)

	for i, n := range historySQLSizes {
		var sel, redraw, reload []time.Duration

		for range historySQLTrials {
			onMain(func() { s.History.Table.SelectRows(0, 0) })
			time.Sleep(jobDetailsSettle)

			sel = append(sel, timedMain(s, func() {
				r := historySQLRow(s, ids[i])
				objc.Msg(s.History.Table.View, "scrollRowToVisible:", int64(r))
				s.History.Table.SelectRows(r, r)
			}))
			time.Sleep(jobDetailsSettle)

			redraw = append(redraw, timedMain(s, func() { objc.Msg(s.History.Table.View, "setNeedsDisplay:", true) }))
			reload = append(reload, timedMain(s, func() { s.History.Table.Reload() }))
		}

		// A tooltip is sized like this (AppKit's tooltip window wraps
		// its text at a fixed width): the row's tooltip is the whole SQL.
		var tip []time.Duration

		for range historySQLTrials {
			tip = append(tip, historySQLTipCost(jobDetailsSQL(n, true, false)))
		}

		name := fmt.Sprintf("%dk", n>>10)
		for k, d := range map[string][]time.Duration{"select": sel, "redraw": redraw, "reload": reload, "tipsize": tip} {
			ph.timing(k+"_"+name, slices.Max(d))
		}

		ops = append(ops, slices.Max(sel))
		notes = append(notes, fmt.Sprintf("%s: select %v redraw %v reload %v tipsize %v", name,
			slices.Max(sel).Round(time.Millisecond), slices.Max(redraw).Round(time.Millisecond), slices.Max(reload).Round(time.Millisecond),
			slices.Max(tip).Round(time.Millisecond)))
	}

	wait := historySQLMenuPing(s, historySQLRow(s, ids[0]))
	ph.timing("ping_in_menu", wait)
	notes = append(notes, fmt.Sprintf("main-queue ping with a context menu open %v (menu closes after %v)",
		wait.Round(time.Millisecond), historySQLMenuOpen))

	return ops, strings.Join(notes, "; ")
}

// historySQLMenuOpen is how long historySQLMenuPing keeps its menu open.
const historySQLMenuOpen = 1500 * time.Millisecond

// historySQLMenuPing opens a context menu over History row r, as a
// right-click does, posts a closure with objc.Main (as the stall
// watchdog does) while the menu is open, and returns how long that
// closure waited. The menu cancels itself after historySQLMenuOpen
// through a perform in the common run loop modes. A wait near
// historySQLMenuOpen means main-thread work does not run during menu
// tracking, so the watchdog reports an open menu as a stall: 1.46 s on
// the GCD main queue (2026-12-03); objc.Main's common-modes run loop
// source (91d7c85) drains it at once (smoke check menu-open-main-runs).
func historySQLMenuPing(s *ui.Shell, r int) time.Duration {
	waited := make(chan time.Duration, 1)

	go func() {
		time.Sleep(300 * time.Millisecond)

		t0 := time.Now()
		done := make(chan struct{})

		objc.Main(func() { close(done) })
		<-done
		waited <- time.Since(t0)
	}()

	onMain(func() {
		tv := s.History.Table.View
		menu := objc.Msg(objc.Msg(objc.Msg(objc.Cls("NSMenu"), "alloc"), "initWithTitle:", objc.String("")), "autorelease")
		objc.Msg(menu, "addItemWithTitle:action:keyEquivalent:", objc.String("Show Details"), objc.SEL(0), objc.String(""))

		modes := objc.Msg(objc.Cls("NSArray"), "arrayWithObject:", objc.String("kCFRunLoopCommonModes"))
		objc.Msg(menu, "performSelector:withObject:afterDelay:inModes:",
			objc.Sel("cancelTracking"), objc.Nil, historySQLMenuOpen.Seconds(), modes)

		rect := objc.Send[appkit.Rect](tv, "rectOfRow:", int64(max(r, 0)))
		// Blocks in menu tracking until the menu closes.
		objc.Send[bool](menu, "popUpMenuPositioningItem:atLocation:inView:", objc.Nil,
			objc.Point{X: rect.Origin.X + 20, Y: rect.Origin.Y + rect.Size.Height/2}, tv)
	})

	select {
	case d := <-waited:
		return d
	case <-time.After(loadTimeout):
		return loadTimeout
	}
}

// historySQLTipWidth is about the width AppKit wraps tooltip text at.
const historySQLTipWidth = 400

// historySQLTipCost times, on the main thread, measuring text wrapped at
// historySQLTipWidth in the tooltip font, as showing it as a tooltip does.
func historySQLTipCost(text string) time.Duration {
	var d time.Duration

	onMain(func() {
		objc.WithPool(func() {
			font := objc.Msg(objc.Cls("NSFont"), "toolTipsFontOfSize:", 0.0)
			attrs := objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", font, objc.String("NSFont"))
			str := objc.String(text)
			t0 := time.Now()

			// NSStringDrawingUsesLineFragmentOrigin
			objc.Send[appkit.Rect](str, "boundingRectWithSize:options:attributes:",
				objc.Size{Width: historySQLTipWidth, Height: 1e7}, uint64(1), attrs)

			d = time.Since(t0)
		})
	})

	return d
}

// historySQLRow is the History row of job id (-1 when not listed).
func historySQLRow(s *ui.Shell, id string) int {
	return slices.IndexFunc(s.History.Rows(), func(r app.JobRow) bool { return r.Ref.JobID == id })
}
